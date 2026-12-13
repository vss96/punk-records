package postgres

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/store"
	"github.com/vss96/punk-records/internal/store/storetest"
)

// openTestStore opens a store on TEST_DATABASE_URL (see `make
// test-integration`), skipping the test when it is not set.
func openTestStore(t *testing.T) *Store {
	t.Helper()
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping PostgreSQL integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st, err := New(ctx, dbURL, storetest.Dim)
	if err != nil {
		t.Fatalf("New postgres store: %v", err)
	}
	t.Cleanup(st.Close)
	return st
}

// TestStoreContract runs the shared store contract, including the HNSW
// crowding check from ADR-0007, against a real PostgreSQL with pgvector.
func TestStoreContract(t *testing.T) {
	storetest.Run(t, openTestStore(t))
}

// TestSearchesCanUseHNSWIndexUnderGenericPlans guards ADR-0007's literal
// dimension predicate and ADR-0011's split between exact and HNSW search. It
// plans the store's own search SQL generically, as PostgreSQL does for a
// cached prepared statement, with sequential scans and sorts disabled so the
// planner takes the partial HNSW index wherever it is eligible. Every
// SearchCascade branch must be able to use it (a dimension bound as a
// parameter would make the index ineligible); FindSimilarInScope must never
// use it, because dedup has to be exact.
func TestSearchesCanUseHNSWIndexUnderGenericPlans(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	var serverVersion int
	if err := st.pool.QueryRow(ctx, "SELECT current_setting('server_version_num')::int").Scan(&serverVersion); err != nil {
		t.Fatalf("server version: %v", err)
	}
	if serverVersion < 160000 {
		t.Skipf("EXPLAIN (GENERIC_PLAN) needs PostgreSQL 16+, server is %d", serverVersion)
	}

	query, err := domain.NewEmbedding("plan-check", []float32{1, 0, 0, 0}, storetest.Dim)
	if err != nil {
		t.Fatal(err)
	}
	scopes := []domain.Scope{domain.TeamScope(uuid.New()), domain.UnitScope(uuid.New()), domain.FunctionScope(uuid.New()), domain.CompanyScope()}
	similar, _, err := similarSQL(store.SimilarScopeQuery{CompanyID: uuid.New(), Scope: scopes[0], Query: query})
	if err != nil {
		t.Fatal(err)
	}
	cascade, _, err := cascadeSQL(store.CascadeSearchQuery{
		CompanyID: uuid.New(), Scopes: scopes, Query: query, Tags: []string{"db"}, Weights: domain.DefaultScopeWeights(),
	}, DefaultExactSearchMaxFacts)
	if err != nil {
		t.Fatal(err)
	}

	index := "idx_facts_embedding_hnsw_4"
	for _, c := range []struct {
		name, sql string
		branches  int
	}{{"FindSimilarInScope", similar, 0}, {"SearchCascade", cascade, len(scopes)}} {
		plan := explainGeneric(t, st, c.sql)
		if got := strings.Count(plan, index); got != c.branches {
			t.Errorf("%s: %d uses of %s under a generic plan, want %d:\n%s", c.name, got, index, c.branches, plan)
		}
	}
}

// openHNSWPathStore opens a store whose SearchCascade sends every non-empty
// scope through the HNSW index (exact-search threshold 0), on connections with
// sorts disabled so the planner takes the index rather than a btree scan plus
// sort, and with the HNSW index for dim. Tests use it to exercise the HNSW
// path and its exact fallback. Each partial HNSW index covers one dimension,
// so a test that fills an index with unusual data gives it a dimension of its
// own and leaves the storetest.Dim index other tests share untouched.
func openHNSWPathStore(t *testing.T, dim int) *Store {
	t.Helper()
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping PostgreSQL integration test")
	}
	u, err := url.Parse(dbURL)
	if err != nil {
		t.Fatalf("TEST_DATABASE_URL must be a URL: %v", err)
	}
	q := u.Query()
	// enable_sort=off works by adding a huge cost to sorts, which would also
	// push every query over PostgreSQL's JIT threshold: keep JIT off.
	q.Set("options", strings.TrimSpace(q.Get("options")+" -c enable_sort=off -c jit=off"))
	u.RawQuery = strings.ReplaceAll(q.Encode(), "+", "%20") // PostgreSQL's options value needs %20, not +
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st, err := New(ctx, u.String(), dim, WithExactSearchMaxFacts(0))
	if err != nil {
		t.Fatalf("New postgres store: %v", err)
	}
	t.Cleanup(st.Close)
	return st
}

// TestHNSWPathDoesNotCrowd runs ADR-0007's crowding check on the HNSW path;
// the shared contract only reaches it for scopes above the exact-search threshold.
func TestHNSWPathDoesNotCrowd(t *testing.T) {
	storetest.NoCrowding(t, openHNSWPathStore(t, storetest.Dim))
}

// TestHNSWPathFallsBackWhenTheIndexMissesFacts reproduces the failure behind
// ADR-0011. Thousands of copies of a few vectors split the HNSW graph into one
// island per vector, so a search starting on the [1,1,0,0] island never reaches
// a [1,0,0,0] fact. FindSimilarInScope (always exact) and SearchCascade (HNSW,
// falling back to exact when it comes up short) must both still find it.
func TestHNSWPathFallsBackWhenTheIndexMissesFacts(t *testing.T) {
	const dim = 5 // its own HNSW index: the duplicates below would degrade a shared one
	st := openHNSWPathStore(t, dim)
	ctx := context.Background()
	const model = "island-check"

	// 15 distinct {0,1}^4 vectors (padded to dim 5), 800 copies each, in one
	// fixed company that later runs reuse rather than delete and re-create
	// (deleting thousands of facts is slow: superseded_by has no index).
	const noiseFacts = 12000
	noise, err := st.UpsertCompany(ctx, "storetest-islands", "Islands")
	if err != nil {
		t.Fatal(err)
	}
	var have int
	if err := st.pool.QueryRow(ctx, "SELECT count(*) FROM facts WHERE company_id = $1", noise.ID).Scan(&have); err != nil {
		t.Fatal(err)
	}
	if have < noiseFacts {
		if _, err := st.pool.Exec(ctx, `
			INSERT INTO facts (company_id, scope_type, content, embedding, embedding_model, embedding_dim)
			SELECT $1, 'company', 'noise ' || g,
			       format('[%s,%s,%s,%s,0]', b & 1, (b >> 1) & 1, (b >> 2) & 1, (b >> 3) & 1)::vector,
			       $2, 5
			FROM generate_series($3::int, $4::int - 1) g, LATERAL (SELECT 1 + g % 15 AS b) v`, noise.ID, model, have, noiseFacts); err != nil {
			t.Fatalf("seed duplicate vectors: %v", err)
		}
	}

	co, err := st.UpsertCompany(ctx, "storetest-"+uuid.NewString(), "Target")
	if err != nil {
		t.Fatal(err)
	}
	unit, err := st.UpsertUnit(ctx, co.ID, "payments", "payments")
	if err != nil {
		t.Fatal(err)
	}
	team, err := st.UpsertTeam(ctx, co.ID, unit.ID, "checkout", "checkout")
	if err != nil {
		t.Fatal(err)
	}
	stored, _ := domain.NewEmbedding(model, []float32{1, 0, 0, 0, 0}, dim)
	fact, err := st.InsertFact(ctx, domain.NewFact{CompanyID: co.ID, Scope: domain.TeamScope(team.ID), Content: "the one fact",
		Confidence: domain.DefaultConfidence, Embedding: stored}, nil)
	if err != nil {
		t.Fatal(err)
	}
	query, _ := domain.NewEmbedding(model, []float32{1, 1, 0, 0, 0}, dim) // similarity 0.7071

	// Whether HNSW alone misses the fact depends on pgvector's graph, so it is
	// logged, not asserted: the store must find the fact either way.
	var annHits int
	if err := st.pool.QueryRow(ctx, `SELECT count(*) FROM (
		SELECT f.id FROM facts f
		WHERE f.company_id = $1 AND f.status = 'active' AND f.embedding_dim = 5 AND f.scope_type = 'team' AND f.team_id = $2
		ORDER BY f.embedding::vector(5) <=> '[1,1,0,0,0]'::vector(5) LIMIT 1) s`, co.ID, team.ID).Scan(&annHits); err != nil {
		t.Fatal(err)
	}
	t.Logf("HNSW alone returned %d of 1 (0 means the fallback was exercised)", annHits)

	similar, err := st.FindSimilarInScope(ctx, store.SimilarScopeQuery{
		CompanyID: co.ID, Scope: domain.TeamScope(team.ID), Query: query, MinSimilarity: 0.5, Limit: 1,
	})
	if err != nil || len(similar) != 1 || similar[0].Fact.ID != fact.ID {
		t.Fatalf("FindSimilarInScope: got %d results (%v), want the one fact", len(similar), err)
	}
	cascade, err := st.SearchCascade(ctx, store.CascadeSearchQuery{
		CompanyID: co.ID, Scopes: []domain.Scope{domain.TeamScope(team.ID)}, Query: query,
		MinSimilarity: 0.5, Limit: 1, PerScopeLimit: 1, Weights: domain.DefaultScopeWeights(),
	})
	if err != nil || len(cascade) != 1 || cascade[0].Fact.ID != fact.ID {
		t.Fatalf("SearchCascade: got %d results (%v), want the one fact", len(cascade), err)
	}
}

// TestHNSWPathRecall measures the HNSW path's recall on realistic data:
// distinct random vectors, one scope larger than the per-scope limit so HNSW
// (not the fallback) answers. It compares SearchCascade with the exact
// FindSimilarInScope. HNSW is approximate, so the bar is a tolerance, not equality.
func TestHNSWPathRecall(t *testing.T) {
	const dim = 8 // its own HNSW index, so duplicate-heavy data from other tests can't lower recall
	st := openHNSWPathStore(t, dim)
	ctx := context.Background()
	const (
		model   = "recall-check"
		facts   = 400
		queries = 60
		k       = 5
		minRec  = 0.9
	)
	rng := rand.New(rand.NewPCG(1, 2))
	randomEmb := func() domain.Embedding {
		for {
			v := make([]float32, dim)
			for i := range v {
				v[i] = float32(rng.NormFloat64())
			}
			if e, err := domain.NewEmbedding(model, v, dim); err == nil {
				return e
			}
		}
	}

	co, err := st.UpsertCompany(ctx, "storetest-"+uuid.NewString(), "Recall")
	if err != nil {
		t.Fatal(err)
	}
	unit, _ := st.UpsertUnit(ctx, co.ID, "payments", "payments")
	team, err := st.UpsertTeam(ctx, co.ID, unit.ID, "checkout", "checkout")
	if err != nil {
		t.Fatal(err)
	}
	scope := domain.TeamScope(team.ID)
	for i := range facts {
		if _, err := st.InsertFact(ctx, domain.NewFact{CompanyID: co.ID, Scope: scope, Content: fmt.Sprintf("fact %d", i),
			Confidence: domain.DefaultConfidence, Embedding: randomEmb()}, nil); err != nil {
			t.Fatal(err)
		}
	}

	found := 0
	for range queries {
		q := randomEmb()
		exact, err := st.FindSimilarInScope(ctx, store.SimilarScopeQuery{CompanyID: co.ID, Scope: scope, Query: q, MinSimilarity: -1, Limit: k})
		if err != nil {
			t.Fatal(err)
		}
		ann, err := st.SearchCascade(ctx, store.CascadeSearchQuery{CompanyID: co.ID, Scopes: []domain.Scope{scope}, Query: q,
			MinSimilarity: -1, Limit: k, PerScopeLimit: k, Weights: domain.DefaultScopeWeights()})
		if err != nil {
			t.Fatal(err)
		}
		want := map[uuid.UUID]bool{}
		for _, r := range exact {
			want[r.Fact.ID] = true
		}
		for _, r := range ann {
			if want[r.Fact.ID] {
				found++
			}
		}
	}
	recall := float64(found) / float64(queries*k)
	t.Logf("HNSW path recall@%d over %d queries: %.3f", k, queries, recall)
	if recall < minRec {
		t.Fatalf("HNSW path recall@%d = %.3f, want >= %.2f", k, recall, minRec)
	}
}

// explainGeneric returns PostgreSQL's generic plan for sql, whose $n
// parameters stay unbound. It uses the simple query protocol, so no values are needed.
func explainGeneric(t *testing.T, st *Store, sql string) string {
	t.Helper()
	conn, err := st.pool.Acquire(context.Background())
	if err != nil {
		t.Fatalf("acquire connection: %v", err)
	}
	defer conn.Release()
	results, err := conn.Conn().PgConn().Exec(context.Background(),
		"BEGIN; SET LOCAL enable_seqscan = off; SET LOCAL enable_sort = off; EXPLAIN (GENERIC_PLAN, COSTS OFF) "+sql+"; ROLLBACK").ReadAll()
	if err != nil {
		t.Fatalf("EXPLAIN (GENERIC_PLAN): %v", err)
	}
	var lines []string
	for _, row := range results[3].Rows {
		lines = append(lines, string(row[0]))
	}
	return strings.Join(lines, "\n")
}
