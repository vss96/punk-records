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

func TestListMigrationFilesAndLockKey(t *testing.T) {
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

	var count int
	if err := st.pool.QueryRow(ctx, "SELECT count(*) FROM schema_migrations WHERE version = '001_init.sql'").Scan(&count); err != nil {
		t.Fatalf("query schema_migrations: %v", err)
	}
	if count != 1 {
		t.Fatalf("001_init.sql count = %d, want 1", count)
	}
}

func TestRunMigrationsIdempotencyAndRollback(t *testing.T) {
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
	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanCancel()
		if _, err := conn.Exec(cleanCtx, "DELETE FROM schema_migrations WHERE version = ANY($1)", []string{v1, v2}); err != nil {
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
