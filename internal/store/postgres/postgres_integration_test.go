package postgres

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/store"
	"github.com/vss96/punk-records/internal/store/storetest"
)

// openTestStore opens a store on TEST_DATABASE_URL (see `make
// test-integration`), skipping the test when it is not set.
func openTestStore(t *testing.T, opts ...Option) *Store {
	t.Helper()
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping PostgreSQL integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st, err := New(ctx, dbURL, storetest.Dim, opts...)
	if err != nil {
		t.Fatalf("New postgres store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// TestStoreContract runs the shared store contract, including the HNSW
// crowding check from ADR-0007, against a real PostgreSQL with pgvector.
func TestStoreContract(t *testing.T) {
	storetest.Run(t, openTestStore(t))
}

// TestPingReportsPostgresReachability checks the probe punkd's /readyz uses.
func TestPingReportsPostgresReachability(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()
	if err := st.Ping(ctx); err != nil {
		t.Fatalf("Ping on an open store: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := st.Ping(ctx); err == nil {
		t.Fatal("Ping on a closed store succeeded; want an error")
	}
}

// TestSearchesCanUseHNSWIndexUnderGenericPlans guards ADR-0007's literal
// dimension predicate and ADR-0011's split between exact and HNSW search. It
// plans the store's own search SQL generically, as PostgreSQL does for a
// cached prepared statement, with sequential scans and sorts disabled so the
// planner takes the partial HNSW index wherever it is eligible. Every branch
// of a cascade Search must be able to use it (a dimension bound as a
// parameter would make the index ineligible); an Exact Search
// (SimilarInScopeQuery) must never use it, because dedup has to be exact.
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
	similar, _, err := searchSQL(store.SimilarInScopeQuery(uuid.New(), scopes[0], query, 0.9, 5), DefaultExactSearchMaxFacts)
	if err != nil {
		t.Fatal(err)
	}
	cascade, _, err := searchSQL(store.SearchQuery{
		UnverifiedWeight: 1,
		CompanyID:        uuid.New(), Scopes: scopes, Query: query, Tags: []string{"db"}, Weights: domain.DefaultScopeWeights(),
	}, DefaultExactSearchMaxFacts)
	if err != nil {
		t.Fatal(err)
	}

	index := "idx_facts_embedding_hnsw_4"
	for _, c := range []struct {
		name, sql string
		branches  int
	}{{"Search (similar in scope)", similar, 0}, {"Search (cascade)", cascade, len(scopes)}} {
		plan := explainGeneric(t, st, c.sql)
		if got := strings.Count(plan, index); got != c.branches {
			t.Errorf("%s: %d uses of %s under a generic plan, want %d:\n%s", c.name, got, index, c.branches, plan)
		}
	}
}

// TestRandomPageCost checks ADR-0022: connections replace PostgreSQL's default,
// and keep a value that somebody chose.
func TestRandomPageCost(t *testing.T) {
	ctx := context.Background()
	read := func(st *Store) (got string) {
		t.Helper()
		if err := st.pool.QueryRow(ctx, "SELECT current_setting('random_page_cost')").Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := read(openHNSWPathStore(t, storetest.Dim)); got != "1.1" {
		t.Errorf("over the default: random_page_cost = %s, want 1.1", got)
	}
	for _, chosen := range []string{"2.5", "4"} { // 4 is also the default
		if got := read(openHNSWPathStore(t, storetest.Dim, "random_page_cost="+chosen)); got != chosen {
			t.Errorf("over a chosen value: random_page_cost = %s, want %s", got, chosen)
		}
	}
}

// openHNSWPathStore opens a store whose cascade Search sends every non-empty
// scope through the HNSW index (exact-search threshold 0), on connections with
// sorts disabled so the planner takes the index rather than a btree scan plus
// sort, and with the HNSW index for dim. Tests use it to exercise the HNSW
// path and its exact fallback. Each partial HNSW index covers one dimension,
// so a test that fills an index with unusual data gives it a dimension of its
// own and leaves the storetest.Dim index other tests share untouched.
// settings are extra "-c name=value" startup options for every connection.
func openHNSWPathStore(t *testing.T, dim int, settings ...string) *Store {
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
	opts := q.Get("options") + " -c enable_sort=off -c jit=off"
	for _, s := range settings {
		opts += " -c " + s
	}
	q.Set("options", strings.TrimSpace(opts))
	u.RawQuery = strings.ReplaceAll(q.Encode(), "+", "%20") // PostgreSQL's options value needs %20, not +
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st, err := New(ctx, u.String(), dim, WithExactSearchMaxFacts(0))
	if err != nil {
		t.Fatalf("New postgres store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// TestHNSWPathDoesNotCrowd runs the shared crowding check with every scope on
// the HNSW path. Its team holds fewer facts than the per-scope limit, so the
// team branch ends in the exact fallback; TestHNSWPathAnswersACrowdedTeam covers
// a team branch that HNSW answers itself.
func TestHNSWPathDoesNotCrowd(t *testing.T) {
	storetest.NoCrowding(t, openHNSWPathStore(t, storetest.Dim))
}

// TestHNSWPathAnswersACrowdedTeam is ADR-0007's crowding check with a team
// big enough to fill its per-scope limit, so the HNSW index, not the exact
// fallback, answers the team branch while 120 closer company facts crowd the
// graph. Vectors are slightly jittered so repeated runs don't fill the index
// with identical vectors.
func TestHNSWPathAnswersACrowdedTeam(t *testing.T) {
	const dim = 6
	st := openHNSWPathStore(t, dim)
	ctx := context.Background()
	const model = "crowd-check"
	vec := func(head []float32, jitterAt int, jitter float32) domain.Embedding {
		v := make([]float32, dim)
		copy(v, head)
		v[jitterAt] = jitter
		e, err := domain.NewEmbedding(model, v, dim)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	co, team := newTeam(t, st)
	for i := range 120 {
		if _, err := st.InsertFact(ctx, domain.NewFact{CompanyID: co.ID, Scope: domain.CompanyScope(), Content: fmt.Sprintf("company fact %d", i),
			Confidence: domain.DefaultConfidence, Embedding: vec([]float32{1}, 4, float32(i+1)/1000)}, nil); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 12 {
		if _, err := st.InsertFact(ctx, domain.NewFact{CompanyID: co.ID, Scope: team, Content: fmt.Sprintf("team fact %d", i),
			Confidence: domain.DefaultConfidence, Embedding: vec([]float32{0.8, 0.6}, 5, float32(i+1)/1000)}, nil); err != nil {
			t.Fatal(err)
		}
	}
	query := vec([]float32{1}, 4, 0)
	q := store.SearchQuery{UnverifiedWeight: 1, CompanyID: co.ID, Scopes: []domain.Scope{team}, Query: query,
		MinSimilarity: 0.5, Limit: 5, PerScopeLimit: 5, Weights: domain.DefaultScopeWeights()}

	for iter := range 10 { // past the ~5 executions after which a generic plan can take over
		res, err := st.Search(ctx, q)
		if err != nil || len(res) != 5 {
			t.Fatalf("iteration %d: team search got %d results (%v), want 5 team facts", iter, len(res), err)
		}
		for _, r := range res {
			if r.Fact.Scope != team {
				t.Fatalf("iteration %d: got %s from %s, want only team facts", iter, r.Fact.Content, r.Fact.Scope)
			}
		}
	}

	plan := explainAnalyzeCascade(t, st, q)
	if line := planLine(plan, "CTE Scan on exact_0"); !strings.Contains(line, "never executed") {
		t.Errorf("the exact fallback ran for a team HNSW could fill (%q):\n%s", line, plan)
	}
	// The index scan may read one row past the limit to finish the tie-break sort.
	if line := planLine(plan, fmt.Sprintf("idx_facts_embedding_hnsw_%d", dim)); planRows(line) < 5 {
		t.Errorf("the HNSW index did not supply the team's 5 rows (%q):\n%s", line, plan)
	}

	// With company weighted down to 0.75, the team facts (about 0.8 * 1.0)
	// outrank company facts (about 1.0 * 0.75) even with both branches on HNSW.
	both := q
	both.Scopes = []domain.Scope{team, domain.CompanyScope()}
	both.Weights = domain.ScopeWeights{Team: 1, Unit: 0.9, Function: 0.85, Company: 0.75}
	res, err := st.Search(ctx, both)
	if err != nil || len(res) != 5 {
		t.Fatalf("cascade: got %d results (%v), want 5", len(res), err)
	}
	for _, r := range res {
		if r.Fact.Scope != team {
			t.Fatalf("cascade: got %s from %s first, want the team facts", r.Fact.Content, r.Fact.Scope)
		}
	}
}

// TestHNSWPathFallsBackWhenTheIndexComesUpShort checks the exact fallback
// without depending on how pgvector builds its graph. 200 noise facts in
// another company sit right next to the query, and hnsw.max_scan_tuples=1 and
// hnsw.ef_search=1 stop every HNSW scan almost at once, so the scan only
// reaches noise and the team's HNSW branch returns fewer rows than the
// per-scope limit. The cascade query must then run its exact path and return
// what exact search returns. The noise lives in one fixed company that later
// runs reuse, like the island test's.
func TestHNSWPathFallsBackWhenTheIndexComesUpShort(t *testing.T) {
	const dim = 7
	st := openHNSWPathStore(t, dim, "hnsw.max_scan_tuples=1", "hnsw.ef_search=1")
	ctx := context.Background()
	const model = "short-check"
	head := make([]float32, dim)
	head[0] = 1
	query, err := domain.NewEmbedding(model, head, dim)
	if err != nil {
		t.Fatal(err)
	}

	const noiseFacts = 200
	noise, err := st.UpsertCompany(ctx, "storetest-short-noise", "Short noise")
	if err != nil {
		t.Fatal(err)
	}
	var have int
	if err := st.pool.QueryRow(ctx, "SELECT count(*) FROM facts WHERE company_id = $1", noise.ID).Scan(&have); err != nil {
		t.Fatal(err)
	}
	for i := have; i < noiseFacts; i++ {
		v := make([]float32, dim)
		v[0] = 1
		v[1+i%(dim-1)] = float32(i+1) / 10000 // distinct, all within a hair of the query
		e, err := domain.NewEmbedding(model, v, dim)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.InsertFact(ctx, domain.NewFact{CompanyID: noise.ID, Scope: domain.CompanyScope(), Content: fmt.Sprintf("noise %d", i),
			Confidence: domain.DefaultConfidence, Embedding: e}, nil); err != nil {
			t.Fatal(err)
		}
	}

	co, team := newTeam(t, st)
	rng := rand.New(rand.NewPCG(3, 4))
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
	for i := range 6 {
		if _, err := st.InsertFact(ctx, domain.NewFact{CompanyID: co.ID, Scope: team, Content: fmt.Sprintf("fact %d", i),
			Confidence: domain.DefaultConfidence, Embedding: randomEmb()}, nil); err != nil {
			t.Fatal(err)
		}
	}
	q := store.SearchQuery{UnverifiedWeight: 1, CompanyID: co.ID, Scopes: []domain.Scope{team}, Query: query,
		MinSimilarity: -1, Limit: 4, PerScopeLimit: 4, Weights: domain.DefaultScopeWeights()}

	exact, err := st.Search(ctx, store.SimilarInScopeQuery(co.ID, team, query, -1, 4))
	if err != nil || len(exact) != 4 {
		t.Fatalf("Search (similar in scope): got %d results (%v), want 4", len(exact), err)
	}
	got, err := st.Search(ctx, q)
	if err != nil || len(got) != len(exact) {
		t.Fatalf("Search (cascade): got %d results (%v), want %d", len(got), err, len(exact))
	}
	for i := range exact {
		if got[i].Fact.ID != exact[i].Fact.ID {
			t.Fatalf("Search (cascade) result %d: got %s, want %s (exact order)", i, got[i].Fact.Content, exact[i].Fact.Content)
		}
	}

	plan := explainAnalyzeCascade(t, st, q)
	if line := planLine(plan, fmt.Sprintf("idx_facts_embedding_hnsw_%d", dim)); line == "" || strings.Contains(line, "never executed") {
		t.Errorf("the HNSW branch did not run (%q):\n%s", line, plan)
	}
	if line := planLine(plan, "CTE Scan on exact_0"); line == "" || strings.Contains(line, "never executed") {
		t.Errorf("the exact fallback did not run after HNSW came up short (%q):\n%s", line, plan)
	}
}

// TestExactSearchMaxFactsAtTheInt64Limit checks the largest threshold still
// works: the query's capped count adds 1 to it, which must not overflow bigint.
func TestExactSearchMaxFactsAtTheInt64Limit(t *testing.T) {
	st := openTestStore(t, WithExactSearchMaxFacts(math.MaxInt))
	ctx := context.Background()
	co, team := newTeam(t, st)
	emb, err := domain.NewEmbedding("limit-check", []float32{1, 0, 0, 0}, storetest.Dim)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.InsertFact(ctx, domain.NewFact{CompanyID: co.ID, Scope: team, Content: "the one fact",
		Confidence: domain.DefaultConfidence, Embedding: emb}, nil); err != nil {
		t.Fatal(err)
	}
	res, err := st.Search(ctx, store.SearchQuery{UnverifiedWeight: 1, CompanyID: co.ID, Scopes: []domain.Scope{team}, Query: emb,
		MinSimilarity: 0.5, Limit: 1, Weights: domain.DefaultScopeWeights()})
	if err != nil || len(res) != 1 {
		t.Fatalf("Search (cascade) with the largest threshold: got %d results (%v), want 1", len(res), err)
	}
}

// TestSupersedeWaitsForAConcurrentStatusChange pins the row lock in
// InsertFact deterministically, which the contract's race test can only hit by
// chance. Another transaction marks the target superseded but has not yet
// committed. InsertFact must queue behind it and, once it commits, see the new
// status and refuse with ErrConflict. A check-then-act version (status read
// without FOR UPDATE, UPDATE without the status guard) reads the old "active"
// instead, stores a second replacement, and overwrites the change.
func TestSupersedeWaitsForAConcurrentStatusChange(t *testing.T) {
	st := openTestStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	co, team := newTeam(t, st)
	emb, err := domain.NewEmbedding("lock-check", []float32{1, 0, 0, 0}, storetest.Dim)
	if err != nil {
		t.Fatal(err)
	}
	newFact := func(content string) domain.NewFact {
		return domain.NewFact{CompanyID: co.ID, Scope: team, Content: content, Confidence: domain.DefaultConfidence, Embedding: emb}
	}
	target, err := st.InsertFact(ctx, newFact("contended"), nil)
	if err != nil {
		t.Fatal(err)
	}

	tx, err := st.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "UPDATE facts SET status = 'superseded', updated_at = now() WHERE id = $1", target.ID); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		_, err := st.InsertFact(ctx, newFact("late replacement"), &target.ID)
		done <- err
	}()

	waitUntilBlocking(ctx, t, st, tx, done)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	if err := <-done; !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("supersede of a fact superseded meanwhile: want ErrConflict, got %v", err)
	}
	got, err := st.GetFact(ctx, co.ID, target.ID)
	if err != nil || got.Status != domain.StatusSuperseded || got.SupersededBy != nil {
		t.Fatalf("target = %+v, %v; want the concurrent change kept: superseded, no superseded_by", got, err)
	}
	if active, err := st.ListFacts(ctx, store.ListFilter{CompanyID: co.ID, Scope: team}); err != nil || len(active) != 0 {
		t.Fatalf("active facts = %d, %v; want none stored", len(active), err)
	}
}

// TestArchiveWaitsForAConcurrentSupersede pins the row lock in ArchiveFact, as
// TestSupersedeWaitsForAConcurrentStatusChange does for InsertFact. Without
// it, the archive reads the old "active" status, waits only at its UPDATE, and
// then overwrites the supersede that committed meanwhile.
func TestArchiveWaitsForAConcurrentSupersede(t *testing.T) {
	st := openTestStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	co, team := newTeam(t, st)
	emb, err := domain.NewEmbedding("lock-check", []float32{1, 0, 0, 0}, storetest.Dim)
	if err != nil {
		t.Fatal(err)
	}
	insert := func(content string) *domain.Fact {
		f, err := st.InsertFact(ctx, domain.NewFact{CompanyID: co.ID, Scope: team, Content: content,
			Confidence: domain.DefaultConfidence, Embedding: emb}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	target, replacement := insert("contended"), insert("replacement")

	tx, err := st.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "UPDATE facts SET status = 'superseded', superseded_by = $1 WHERE id = $2", replacement.ID, target.ID); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() { done <- st.ArchiveFact(ctx, co.ID, target.ID) }()
	waitUntilBlocking(ctx, t, st, tx, done)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	if err := <-done; !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("archive of a fact superseded meanwhile: want ErrConflict, got %v", err)
	}
	got, err := st.GetFact(ctx, co.ID, target.ID)
	if err != nil || got.Status != domain.StatusSuperseded || got.SupersededBy == nil || *got.SupersededBy != replacement.ID {
		t.Fatalf("target = %+v, %v; want still superseded by %s", got, err, replacement.ID)
	}
}

// TestVerifyWaitsForAConcurrentSupersede pins the row lock in VerifyFact. Without
// it, the verification reads the old "active" status, waits only at its UPDATE,
// and then marks a fact verified that was replaced meanwhile.
func TestVerifyWaitsForAConcurrentSupersede(t *testing.T) {
	st := openTestStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	co, team := newTeam(t, st)
	emb, err := domain.NewEmbedding("lock-check", []float32{1, 0, 0, 0}, storetest.Dim)
	if err != nil {
		t.Fatal(err)
	}
	insert := func(content string) *domain.Fact {
		f, err := st.InsertFact(ctx, domain.NewFact{CompanyID: co.ID, Scope: team, Content: content,
			Confidence: domain.DefaultConfidence, Embedding: emb}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	target, replacement := insert("contended"), insert("replacement")

	tx, err := st.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "UPDATE facts SET status = 'superseded', superseded_by = $1 WHERE id = $2", replacement.ID, target.ID); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		_, err := st.VerifyFact(ctx, co.ID, target.ID, store.Verification{By: "alice"})
		done <- err
	}()
	waitUntilBlocking(ctx, t, st, tx, done)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	if err := <-done; !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("verification of a fact superseded meanwhile: want ErrConflict, got %v", err)
	}
	got, err := st.GetFact(ctx, co.ID, target.ID)
	if err != nil || got.Status != domain.StatusSuperseded || got.LastVerifiedAt != nil || got.SupersededBy == nil || *got.SupersededBy != replacement.ID {
		t.Fatalf("target = %+v, %v; want it superseded by %s and not verified", got, err, replacement.ID)
	}
}

// waitUntilBlocking returns once another connection waits for a lock tx holds.
// It fails the test if the operation reporting to done finishes first.
func waitUntilBlocking(ctx context.Context, t *testing.T, st *Store, tx pgx.Tx, done <-chan error) {
	t.Helper()
	holder := tx.Conn().PgConn().PID()
	for blocked := false; !blocked; {
		select {
		case err := <-done:
			t.Fatalf("operation finished (%v) without waiting for the open transaction on its target", err)
		case <-ctx.Done():
			t.Fatal("timed out waiting for the operation to block on the target row")
		case <-time.After(10 * time.Millisecond):
		}
		if err := st.pool.QueryRow(ctx,
			"SELECT count(*) > 0 FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid))", int32(holder),
		).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
	}
}

// newTeam creates a company with one unit and one team, and returns the
// company and the team's scope.
func newTeam(t *testing.T, st *Store) (*domain.Company, domain.Scope) {
	t.Helper()
	ctx := context.Background()
	co, err := st.UpsertCompany(ctx, "storetest-"+uuid.NewString(), "Test Co")
	if err != nil {
		t.Fatal(err)
	}
	unit, err := st.UpsertUnit(ctx, co.Slug, "payments", "payments")
	if err != nil {
		t.Fatal(err)
	}
	team, err := st.UpsertTeam(ctx, co.Slug, unit.Slug, "checkout", "checkout")
	if err != nil {
		t.Fatal(err)
	}
	return co, domain.TeamScope(team.ID)
}

// explainAnalyzeCascade runs the store's cascade Search query for q under
// EXPLAIN ANALYZE, on the store's own connections and settings, and returns
// the plan. Nodes PostgreSQL skipped show "(never executed)".
func explainAnalyzeCascade(t *testing.T, st *Store, q store.SearchQuery) string {
	t.Helper()
	sql, args, err := searchSQL(q, st.exactSearchMaxFacts)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := st.pool.Query(context.Background(), "EXPLAIN (ANALYZE, COSTS OFF, TIMING OFF, SUMMARY OFF) "+sql, args...)
	if err != nil {
		t.Fatalf("EXPLAIN ANALYZE: %v", err)
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(lines, "\n")
}

// planRows returns the "actual rows=N" count on a plan line, or -1 when the
// node never ran or the line has none.
func planRows(line string) int {
	_, after, ok := strings.Cut(line, "actual rows=")
	if !ok {
		return -1
	}
	n := 0
	for _, c := range after {
		if c < '0' || c > '9' {
			break
		}
		n = n*10 + int(c-'0')
	}
	return n
}

// planLine returns the first line of plan containing substr, or "".
func planLine(plan, substr string) string {
	for _, line := range strings.Split(plan, "\n") {
		if strings.Contains(line, substr) {
			return strings.TrimSpace(line)
		}
	}
	return ""
}

// TestHNSWPathFallsBackWhenTheIndexMissesFacts reproduces the failure behind
// ADR-0011. Thousands of copies of a few vectors split the HNSW graph into one
// island per vector, so a search starting on the [1,1,0,0] island never reaches
// a [1,0,0,0] fact. Search with SimilarInScopeQuery (always exact) and a cascade Search (HNSW,
// falling back to exact when it comes up short) must both still find it.
func TestHNSWPathFallsBackWhenTheIndexMissesFacts(t *testing.T) {
	const dim = 5 // its own HNSW index: the duplicates below would degrade a shared one
	st := openHNSWPathStore(t, dim)
	ctx := context.Background()
	const model = "island-check"

	// 15 distinct {0,1}^4 vectors (padded to dim 5), 800 copies each, in one
	// fixed company that later runs reuse rather than delete and re-create.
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
	unit, err := st.UpsertUnit(ctx, co.Slug, "payments", "payments")
	if err != nil {
		t.Fatal(err)
	}
	team, err := st.UpsertTeam(ctx, co.Slug, unit.Slug, "checkout", "checkout")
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

	similar, err := st.Search(ctx, store.SimilarInScopeQuery(co.ID, domain.TeamScope(team.ID), query, 0.5, 1))
	if err != nil || len(similar) != 1 || similar[0].Fact.ID != fact.ID {
		t.Fatalf("Search (similar in scope): got %d results (%v), want the one fact", len(similar), err)
	}
	cascade, err := st.Search(ctx, store.SearchQuery{
		UnverifiedWeight: 1,
		CompanyID:        co.ID, Scopes: []domain.Scope{domain.TeamScope(team.ID)}, Query: query,
		MinSimilarity: 0.5, Limit: 1, PerScopeLimit: 1, Weights: domain.DefaultScopeWeights(),
	})
	if err != nil || len(cascade) != 1 || cascade[0].Fact.ID != fact.ID {
		t.Fatalf("Search (cascade): got %d results (%v), want the one fact", len(cascade), err)
	}
}

// TestHNSWPathRecall measures the HNSW path's recall on realistic data:
// distinct random vectors, one scope larger than the per-scope limit so HNSW
// (not the fallback) answers. It compares a cascade Search with the exact
// SimilarInScopeQuery Search. HNSW is approximate, so the bar is a tolerance, not equality.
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
	unit, _ := st.UpsertUnit(ctx, co.Slug, "payments", "payments")
	team, err := st.UpsertTeam(ctx, co.Slug, unit.Slug, "checkout", "checkout")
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
		exact, err := st.Search(ctx, store.SimilarInScopeQuery(co.ID, scope, q, -1, k))
		if err != nil {
			t.Fatal(err)
		}
		ann, err := st.Search(ctx, store.SearchQuery{UnverifiedWeight: 1, CompanyID: co.ID, Scopes: []domain.Scope{scope}, Query: q,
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

// TestEmbeddingsAreStoredInTheRow checks that a fact with a 768-dimension
// embedding, which PostgreSQL would move out of line by default, keeps it in
// its row, and that one too large for a page still stores (ADR-0024).
func TestEmbeddingsAreStoredInTheRow(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()
	var optionSet bool
	if err := st.pool.QueryRow(ctx, "SELECT coalesce('toast_tuple_target=8160' = ANY(reloptions), false) FROM pg_class WHERE oid = 'facts'::regclass").Scan(&optionSet); err != nil {
		t.Fatal(err)
	}
	if !optionSet {
		t.Error("facts has no toast_tuple_target=8160")
	}
	var canTell bool
	if err := st.pool.QueryRow(ctx, "SELECT current_setting('server_version_num')::int >= 170000").Scan(&canTell); err != nil {
		t.Fatal(err)
	}
	if !canTell {
		t.Skip("pg_column_toast_chunk_id needs PostgreSQL 17")
	}
	co, team := newTeam(t, st)
	for _, tc := range []struct {
		dim   int
		inRow bool
	}{{768, true}, {1536, true}, {3072, false}} {
		vec := make([]float32, tc.dim)
		for i := range vec {
			vec[i] = float32(i%7) + 0.5
		}
		emb, err := domain.NewEmbedding("row-check", vec, tc.dim)
		if err != nil {
			t.Fatal(err)
		}
		f, err := st.InsertFact(ctx, domain.NewFact{CompanyID: co.ID, Scope: team, Content: strings.Repeat("a fact of the usual length. ", 15),
			Confidence: domain.DefaultConfidence, Embedding: emb}, nil)
		if err != nil {
			t.Fatal(err)
		}
		var embeddingInRow, contentInRow bool
		if err := st.pool.QueryRow(ctx, `SELECT pg_column_toast_chunk_id(embedding) IS NULL, pg_column_toast_chunk_id(content) IS NULL
			FROM facts WHERE id = $1`, f.ID).Scan(&embeddingInRow, &contentInRow); err != nil {
			t.Fatal(err)
		}
		if embeddingInRow != tc.inRow || !contentInRow {
			t.Errorf("%d dimensions: embedding in row = %v, want %v; content in row = %v, want true", tc.dim, embeddingInRow, tc.inRow, contentInRow)
		}
	}
}
