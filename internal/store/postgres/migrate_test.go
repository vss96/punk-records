package postgres

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func TestListMigrationFilesDirectivesAndLockKey(t *testing.T) {
	fsys := fstest.MapFS{
		"002_second.sql":      {Data: []byte("SELECT 2;")},
		"001_first.sql":       {Data: []byte("SELECT 1;")},
		"README.md":           {Data: []byte("# ignore")},
		"nested/003_skip.sql": {Data: []byte("SELECT 3;")},
	}

	files, err := listMigrationFiles(fsys)
	if err != nil {
		t.Fatalf("listMigrationFiles: %v", err)
	}
	want := []string{"001_first.sql", "002_second.sql"}
	if !slices.Equal(files, want) {
		t.Fatalf("files = %v, want %v", files, want)
	}

	if !hasNoTransactionDirective([]byte("\n  -- no-transaction \nVACUUM;\n")) {
		t.Fatal("expected -- no-transaction header to be detected")
	}
	if hasNoTransactionDirective([]byte("SELECT 1;\n-- no-transaction\n")) {
		t.Fatal("trailing -- no-transaction comment must not opt out of transactions")
	}

	k1 := migrationLockKey(migrationLockNamespace)
	k2 := migrationLockKey(migrationLockNamespace)
	if k1 <= 0 || k1 != k2 {
		t.Fatalf("migrationLockKey = %d / %d, want positive deterministic key", k1, k2)
	}
}

func TestStorePingAndSchemaMigrationsTable(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	if err := st.Ping(ctx); err != nil {
		t.Fatalf("Ping: %v", err)
	}

	var checksum string
	if err := st.pool.QueryRow(ctx, "SELECT checksum FROM schema_migrations WHERE version = '001_init.sql'").Scan(&checksum); err != nil {
		t.Fatalf("query schema_migrations: %v", err)
	}
	if checksum == "" {
		t.Fatalf("expected non-empty SHA-256 checksum for 001_init.sql")
	}
}

// Deleting a fact makes PostgreSQL look up the facts it superseded, to null
// their superseded_by. Without an index that is a table scan per deleted row.
func TestSupersededByLookupUsesAnIndex(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	tx, err := st.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// The test table may be too small for the planner to prefer any index.
	if _, err := tx.Exec(ctx, "SET LOCAL enable_seqscan = off"); err != nil {
		t.Fatal(err)
	}
	rows, err := tx.Query(ctx, "EXPLAIN SELECT 1 FROM facts WHERE superseded_by = '"+uuid.NewString()+"'")
	if err != nil {
		t.Fatal(err)
	}
	plan, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(plan, "\n"); !strings.Contains(got, "idx_facts_superseded_by") {
		t.Fatalf("superseded_by lookup does not use idx_facts_superseded_by:\n%s", got)
	}
}

func TestRunMigrationsIdempotencyChecksumAndRollback(t *testing.T) {
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping PostgreSQL migration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Ensure baseline schema and schema_migrations exist first.
	_ = openTestStore(t)

	conn, err := pgx.Connect(ctx, dbURL)
	if err != nil {
		t.Fatalf("pgx.Connect: %v", err)
	}
	// A cleanup, not a defer: cleanups run last-in, first-out after the test
	// returns, so the connection must still be open for the cleanup below.
	t.Cleanup(func() { _ = conn.Close(context.Background()) })

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")
	table := "mig_test_" + suffix
	v1 := "zz_test_" + suffix + "_001.sql"
	v2 := "zz_test_" + suffix + "_002.sql"
	v3 := "zz_test_" + suffix + "_003.sql"
	v4 := "zz_test_" + suffix + "_004.sql"
	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanCancel()
		if _, err := conn.Exec(cleanCtx, "DELETE FROM schema_migrations WHERE version = ANY($1)", []string{v1, v2, v3, v4}); err != nil {
			t.Errorf("cleanup schema_migrations: %v", err)
		}
		if _, err := conn.Exec(cleanCtx, fmt.Sprintf("DROP TABLE IF EXISTS %s", table)); err != nil {
			t.Errorf("cleanup %s: %v", table, err)
		}
	})

	fs1 := fstest.MapFS{
		v1: {Data: []byte(fmt.Sprintf("CREATE TABLE %s (n INT NOT NULL); INSERT INTO %s (n) VALUES (1);", table, table))},
	}
	if err := runMigrationsFS(ctx, conn, fs1); err != nil {
		t.Fatalf("first runMigrationsFS: %v", err)
	}
	// Running again must skip v1 rather than inserting a second row.
	if err := runMigrationsFS(ctx, conn, fs1); err != nil {
		t.Fatalf("second runMigrationsFS: %v", err)
	}

	var rowsCount int
	if err := conn.QueryRow(ctx, fmt.Sprintf("SELECT count(*) FROM %s", table)).Scan(&rowsCount); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	if rowsCount != 1 {
		t.Fatalf("rowsCount = %d, want 1 (migration v1 should only run once)", rowsCount)
	}

	// Modifying an already-applied migration file must fail with a checksum mismatch.
	tampered := fstest.MapFS{
		v1: {Data: []byte(fmt.Sprintf("CREATE TABLE %s (n INT NOT NULL); INSERT INTO %s (n) VALUES (99);", table, table))},
	}
	if err := runMigrationsFS(ctx, conn, tampered); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("tampered migration: want checksum mismatch error, got %v", err)
	}

	// A failing migration must roll back its DML/DDL and not be recorded.
	fs2 := fstest.MapFS{
		v1: fs1[v1],
		v2: {Data: []byte(fmt.Sprintf("INSERT INTO %s (n) VALUES (2); INVALID SQL SYNTAX;", table))},
	}
	if err := runMigrationsFS(ctx, conn, fs2); err == nil {
		t.Fatalf("expected error from invalid migration v2")
	}

	if err := conn.QueryRow(ctx, fmt.Sprintf("SELECT count(*) FROM %s", table)).Scan(&rowsCount); err != nil {
		t.Fatalf("count %s after rollback: %v", table, err)
	}
	if rowsCount != 1 {
		t.Fatalf("rowsCount after rollback = %d, want 1", rowsCount)
	}

	var v2Recorded int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM schema_migrations WHERE version = $1", v2).Scan(&v2Recorded); err != nil {
		t.Fatalf("query v2 record: %v", err)
	}
	if v2Recorded != 0 {
		t.Fatalf("failed migration %s was recorded in schema_migrations", v2)
	}

	// `-- no-transaction` runs statements (such as VACUUM) that PostgreSQL forbids inside a transaction block.
	fs3 := fstest.MapFS{
		v1: fs1[v1],
		v3: {Data: []byte(fmt.Sprintf("-- no-transaction\nVACUUM %s;", table))},
	}
	if err := runMigrationsFS(ctx, conn, fs3); err != nil {
		t.Fatalf("no-transaction VACUUM migration: %v", err)
	}

	// Several statements in one no-transaction file would run as one implicit
	// transaction, so the runner refuses them and records nothing.
	fs4 := fstest.MapFS{
		v1: fs1[v1],
		v3: fs3[v3],
		// Statements that would succeed together in an implicit transaction,
		// so only the one-statement rule can reject the file.
		v4: {Data: []byte("-- no-transaction\nSELECT 1; SELECT 2;")},
	}
	err = runMigrationsFS(ctx, conn, fs4)
	if err == nil || !strings.Contains(err.Error(), "exactly one statement") {
		t.Fatalf("multi-statement no-transaction migration: got %v, want an exactly-one-statement error", err)
	}
	var v4Recorded int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM schema_migrations WHERE version = $1", v4).Scan(&v4Recorded); err != nil {
		t.Fatalf("query v4 record: %v", err)
	}
	if v4Recorded != 0 {
		t.Fatalf("rejected migration %s was recorded in schema_migrations", v4)
	}
}

func TestConcurrentStoreInitSerializesMigrations(t *testing.T) {
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping concurrent migration test")
	}

	// A dimension no other test uses, so dropping its HNSW index before each
	// round makes every round race on creating it, as on a fresh database.
	const (
		workers = 8
		rounds  = 5
		dim     = 9
	)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	conn, err := pgx.Connect(ctx, dbURL)
	if err != nil {
		t.Fatalf("pgx.Connect: %v", err)
	}
	defer func() { _ = conn.Close(context.Background()) }()

	for round := range rounds {
		// Only the index for this test's dimension is dropped; on the first round
		// the facts table may not exist yet, which IF EXISTS tolerates.
		if _, err := conn.Exec(ctx, fmt.Sprintf("DROP INDEX IF EXISTS idx_facts_embedding_hnsw_%d", dim)); err != nil {
			t.Fatalf("drop index: %v", err)
		}

		var wg sync.WaitGroup
		errs := make(chan error, workers)
		for range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				st, err := New(ctx, dbURL, dim)
				if err != nil {
					errs <- err
					return
				}
				_ = st.Close()
			}()
		}
		wg.Wait()
		close(errs)

		for err := range errs {
			t.Errorf("round %d: concurrent New failed: %v", round, err)
		}
	}
}
