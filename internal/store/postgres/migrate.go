package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash/fnv"
	"io/fs"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/vss96/punk-records/migrations"
)

const (
	migrationLockNamespace       = "punk-records.schema_migrations"
	defaultMigrationLockTimeout  = 30 * time.Second
	noTransactionMigrationHeader = "-- no-transaction"
)

// RunMigrations acquires a PostgreSQL session advisory lock, ensures the
// schema_migrations tracking table exists, verifies SHA-256 checksums of
// previously applied migrations, and applies each unapplied embedded .sql file
// in lexical order.
//
// Each migration runs inside a transaction unless its first non-blank line is
// `-- no-transaction` (for statements such as CREATE INDEX CONCURRENTLY). Such
// a file must hold exactly one statement; put each in its own file.
// Because RunMigrations uses a session-level advisory lock, conn must be a
// direct or session-pooled PostgreSQL connection (not PgBouncer transaction pooling),
// and should be called on a plain connection before pgxpool registers pgvector
// types so that `CREATE EXTENSION IF NOT EXISTS vector` runs first.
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
// with IF NOT EXISTS. When ctx has no deadline, lock acquisition is bounded by
// defaultMigrationLockTimeout so startup cannot hang forever on a wedged peer.
func withMigrationLock(ctx context.Context, conn *pgx.Conn, fn func() error) error {
	lockKey := migrationLockKey(migrationLockNamespace)
	lockCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		lockCtx, cancel = context.WithTimeout(ctx, defaultMigrationLockTimeout)
		defer cancel()
	}
	if _, err := conn.Exec(lockCtx, "SELECT pg_advisory_lock($1)", lockKey); err != nil {
		return fmt.Errorf("acquire migration advisory lock: %w", err)
	}
	defer func() {
		unlockCtx, unlockCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer unlockCancel()
		_, _ = conn.Exec(unlockCtx, "SELECT pg_advisory_unlock($1)", lockKey)
	}()
	return fn()
}

func applyPendingMigrations(ctx context.Context, conn *pgx.Conn, fsys fs.FS, files []string) error {
	if _, err := conn.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version    TEXT PRIMARY KEY,
			checksum   TEXT NOT NULL DEFAULT '',
			applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
		);
		ALTER TABLE schema_migrations ADD COLUMN IF NOT EXISTS checksum TEXT NOT NULL DEFAULT '';
	`); err != nil {
		return fmt.Errorf("ensure schema_migrations table: %w", err)
	}

	applied, err := loadAppliedMigrations(ctx, conn)
	if err != nil {
		return err
	}

	for _, name := range files {
		sqlBytes, err := fs.ReadFile(fsys, name)
		if err != nil {
			return fmt.Errorf("read migration %s: %w", name, err)
		}
		sum := migrationChecksum(sqlBytes)
		if recordedSum, ok := applied[name]; ok {
			if recordedSum != "" && recordedSum != sum {
				return fmt.Errorf("migration %s checksum mismatch: recorded %s, current %s (add a new migration file instead of editing an applied one)", name, recordedSum, sum)
			}
			if recordedSum == "" {
				if _, err := conn.Exec(ctx, "UPDATE schema_migrations SET checksum = $2 WHERE version = $1", name, sum); err != nil {
					return fmt.Errorf("backfill checksum for migration %s: %w", name, err)
				}
			}
			continue
		}
		if err := applyMigration(ctx, conn, name, sqlBytes, sum); err != nil {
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

func loadAppliedMigrations(ctx context.Context, conn *pgx.Conn) (map[string]string, error) {
	rows, err := conn.Query(ctx, "SELECT version, checksum FROM schema_migrations")
	if err != nil {
		return nil, fmt.Errorf("query schema_migrations: %w", err)
	}
	defer rows.Close()

	applied := make(map[string]string)
	for rows.Next() {
		var version, checksum string
		if err := rows.Scan(&version, &checksum); err != nil {
			return nil, fmt.Errorf("scan schema_migrations row: %w", err)
		}
		applied[version] = checksum
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate schema_migrations: %w", err)
	}
	return applied, nil
}

func applyMigration(ctx context.Context, conn *pgx.Conn, name string, sqlBytes []byte, checksum string) error {
	if hasNoTransactionDirective(sqlBytes) {
		// The extended protocol takes exactly one statement. The simple
		// protocol (which pgx's Exec uses whenever there are no arguments)
		// would run several in one implicit transaction, which is what this
		// directive avoids.
		if _, err := conn.PgConn().ExecParams(ctx, string(sqlBytes), nil, nil, nil, nil).Close(); err != nil {
			return fmt.Errorf("execute migration %s (a -- no-transaction migration must hold exactly one statement): %w", name, err)
		}
		if _, err := conn.Exec(ctx, "INSERT INTO schema_migrations (version, checksum) VALUES ($1, $2)", name, checksum); err != nil {
			return fmt.Errorf("record migration %s: %w", name, err)
		}
		return nil
	}

	tx, err := conn.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin migration %s: %w", name, err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, string(sqlBytes)); err != nil {
		return fmt.Errorf("execute migration %s: %w", name, err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO schema_migrations (version, checksum) VALUES ($1, $2)", name, checksum); err != nil {
		return fmt.Errorf("record migration %s: %w", name, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit migration %s: %w", name, err)
	}
	return nil
}

func hasNoTransactionDirective(sqlBytes []byte) bool {
	for _, line := range strings.Split(string(sqlBytes), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		return trimmed == noTransactionMigrationHeader
	}
	return false
}

func migrationChecksum(sqlBytes []byte) string {
	sum := sha256.Sum256(sqlBytes)
	return hex.EncodeToString(sum[:])
}

func migrationLockKey(namespace string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(namespace))
	// Mask the sign bit so the key fits PostgreSQL's signed 64-bit bigint cleanly.
	return int64(h.Sum64() & 0x7fffffffffffffff)
}
