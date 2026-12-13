package postgres

import (
	"context"
	"fmt"
	"hash/fnv"
	"io/fs"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/vss96/punk-records/migrations"
)

const migrationLockNamespace = "punk-records.schema_migrations"

// RunMigrations acquires a PostgreSQL session advisory lock, ensures the
// schema_migrations tracking table exists, and applies each unapplied embedded
// .sql file in lexical order inside its own transaction.
// It should be called on a plain connection before pgxpool registers pgvector types so that
// `CREATE EXTENSION IF NOT EXISTS vector` runs first.
func RunMigrations(ctx context.Context, conn *pgx.Conn) error {
	return runMigrationsFS(ctx, conn, migrations.FS)
}

func runMigrationsFS(ctx context.Context, conn *pgx.Conn, fsys fs.FS) error {
	files, err := listMigrationFiles(fsys)
	if err != nil {
		return err
	}

	return withMigrationLock(ctx, conn, func() error {
		return applyPendingMigrations(ctx, conn, fsys, files)
	})
}

// withMigrationLock runs fn while conn holds the session advisory lock that
// serializes schema changes across instances: migrations, and the HNSW index
// EnsureVectorIndex creates, which PostgreSQL cannot create concurrently even
// with IF NOT EXISTS.
func withMigrationLock(ctx context.Context, conn *pgx.Conn, fn func() error) error {
	lockKey := migrationLockKey(migrationLockNamespace)
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", lockKey); err != nil {
		return fmt.Errorf("acquire migration advisory lock: %w", err)
	}
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_, _ = conn.Exec(unlockCtx, "SELECT pg_advisory_unlock($1)", lockKey)
	}()
	return fn()
}

func applyPendingMigrations(ctx context.Context, conn *pgx.Conn, fsys fs.FS, files []string) error {
	if _, err := conn.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version    TEXT PRIMARY KEY,
			applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)
	`); err != nil {
		return fmt.Errorf("ensure schema_migrations table: %w", err)
	}

	applied, err := loadAppliedMigrations(ctx, conn)
	if err != nil {
		return err
	}

	for _, name := range files {
		if applied[name] {
			continue
		}
		if err := applyMigration(ctx, conn, fsys, name); err != nil {
			return err
		}
	}
	return nil
}

func listMigrationFiles(fsys fs.FS) ([]string, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("read embedded migrations: %w", err)
	}
	var files []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			files = append(files, e.Name())
		}
	}
	sort.Strings(files)
	return files, nil
}

func loadAppliedMigrations(ctx context.Context, conn *pgx.Conn) (map[string]bool, error) {
	rows, err := conn.Query(ctx, "SELECT version FROM schema_migrations")
	if err != nil {
		return nil, fmt.Errorf("query schema_migrations: %w", err)
	}
	defer rows.Close()

	applied := make(map[string]bool)
	for rows.Next() {
		var version string
		if err := rows.Scan(&version); err != nil {
			return nil, fmt.Errorf("scan schema_migrations version: %w", err)
		}
		applied[version] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate schema_migrations: %w", err)
	}
	return applied, nil
}

func applyMigration(ctx context.Context, conn *pgx.Conn, fsys fs.FS, name string) error {
	sqlBytes, err := fs.ReadFile(fsys, name)
	if err != nil {
		return fmt.Errorf("read migration %s: %w", name, err)
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin migration %s: %w", name, err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, string(sqlBytes)); err != nil {
		return fmt.Errorf("execute migration %s: %w", name, err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO schema_migrations (version) VALUES ($1)", name); err != nil {
		return fmt.Errorf("record migration %s: %w", name, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit migration %s: %w", name, err)
	}
	return nil
}

func migrationLockKey(namespace string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(namespace))
	// Mask the sign bit so the key fits PostgreSQL's signed 64-bit bigint cleanly.
	return int64(h.Sum64() & 0x7fffffffffffffff)
}
