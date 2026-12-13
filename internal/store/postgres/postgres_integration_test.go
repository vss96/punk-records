package postgres

import (
	"context"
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
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// TestStoreContract runs the shared store contract, including the HNSW
// crowding check from ADR-0007, against a real PostgreSQL with pgvector.
func TestStoreContract(t *testing.T) {
	storetest.Run(t, openTestStore(t))
}

// TestSearchesCanUseHNSWIndexUnderGenericPlans guards ADR-0007's literal
// dimension predicate. It plans the store's own search SQL generically, as
// PostgreSQL does for a cached prepared statement, with sequential scans and
// sorts disabled so the planner takes the partial HNSW index wherever it is
// eligible. Every per-scope branch must use it; a dimension bound as a
// parameter would make the index ineligible.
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
	similar, _, err := searchSQL(store.SimilarInScopeQuery(uuid.New(), scopes[0], query, 0.9, 5))
	if err != nil {
		t.Fatal(err)
	}
	cascade, _, err := searchSQL(store.SearchQuery{
		CompanyID: uuid.New(), Scopes: scopes, Query: query, Tags: []string{"db"}, Weights: domain.DefaultScopeWeights(),
	})
	if err != nil {
		t.Fatal(err)
	}

	index := "idx_facts_embedding_hnsw_4"
	for _, c := range []struct {
		name, sql string
		branches  int
	}{{"Search (similar in scope)", similar, 1}, {"Search (cascade)", cascade, len(scopes)}} {
		plan := explainGeneric(t, st, c.sql)
		if got := strings.Count(plan, index); got != c.branches {
			t.Errorf("%s: %d of %d branches use %s under a generic plan:\n%s", c.name, got, c.branches, index, plan)
		}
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
