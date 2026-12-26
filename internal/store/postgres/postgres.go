package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pgvector/pgvector-go"
	pgxvec "github.com/pgvector/pgvector-go/pgx"
	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/store"
)

// DefaultExactSearchMaxFacts is the scope size at or below which Search
// ranks a scope by exact distance instead of the HNSW index; see ADR-0011 and ADR-0022.
const DefaultExactSearchMaxFacts = 2500

// Store persists organizational hierarchies and fact embeddings in PostgreSQL + pgvector.
type Store struct {
	pool *pgxpool.Pool
	// exactSearchMaxFacts: Search scopes with at most this many
	// matching facts are searched exactly; larger ones use HNSW.
	exactSearchMaxFacts int
}

// Option configures a Store.
type Option func(*Store)

// WithExactSearchMaxFacts sets the scope size at or below which Search
// searches a scope exactly rather than through the HNSW index. 0 sends every
// non-empty scope through HNSW (still with the exact fallback when HNSW comes
// up short). Negative values are ignored.
func WithExactSearchMaxFacts(n int) Option {
	return func(s *Store) {
		if n >= 0 {
			s.exactSearchMaxFacts = n
		}
	}
}

// New runs migrations on a bootstrap connection (so the vector extension exists first),
// opens a pgxpool.Pool with pgvector type registration, and ensures an HNSW index when
// embeddingDim is between 1 and 2000.
func New(ctx context.Context, databaseURL string, embeddingDim int, opts ...Option) (*Store, error) {
	if strings.TrimSpace(databaseURL) == "" {
		return nil, fmt.Errorf("database URL is required")
	}

	bootConn, err := pgx.Connect(ctx, databaseURL)
	if err != nil {
		return nil, fmt.Errorf("connect bootstrap postgres: %w", err)
	}
	if err := RunMigrations(ctx, bootConn); err != nil {
		_ = bootConn.Close(ctx)
		return nil, err
	}
	var vectorVersion string
	if err := bootConn.QueryRow(ctx, "SELECT extversion FROM pg_extension WHERE extname = 'vector'").Scan(&vectorVersion); err != nil {
		_ = bootConn.Close(ctx)
		return nil, fmt.Errorf("read pgvector version: %w", err)
	}
	iterativeScan := supportsIterativeScan(vectorVersion)
	if !iterativeScan {
		slog.Warn("pgvector older than 0.8 has no HNSW iterative scan: a scope with few facts can be crowded out of searches by broader scopes (ADR-0007)",
			"pgvector_version", vectorVersion)
	}
	if err := bootConn.Close(ctx); err != nil {
		return nil, fmt.Errorf("close bootstrap postgres connection: %w", err)
	}

	poolCfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database URL: %w", err)
	}
	poolCfg.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		if err := pgxvec.RegisterTypes(ctx, conn); err != nil {
			return err
		}
		// pgvector 0.8+ iterative HNSW scanning keeps per-scope WHERE filters from
		// being starved by ef_search when broader scopes hold many closer vectors.
		// The version is checked rather than the SET's result: on older pgvector,
		// PostgreSQL can accept the unknown setting as an inert placeholder.
		if iterativeScan {
			if _, err := conn.Exec(ctx, "SET hnsw.iterative_scan = 'relaxed_order'"); err != nil {
				return fmt.Errorf("enable hnsw.iterative_scan: %w", err)
			}
		}
		// PostgreSQL's default, 4, is for spinning disks. With it the planner
		// sorts every fact of a scope of about 10,000 rather than read the HNSW
		// index. A server or DATABASE_URL that sets any value keeps it (ADR-0022).
		if _, err := conn.Exec(ctx, "SELECT set_config('random_page_cost', '1.1', false) FROM pg_settings WHERE name = 'random_page_cost' AND source = 'default'"); err != nil {
			return fmt.Errorf("set random_page_cost: %w", err)
		}
		return nil
	}

	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		return nil, fmt.Errorf("create pgx pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping postgres pool: %w", err)
	}

	st := &Store{pool: pool, exactSearchMaxFacts: DefaultExactSearchMaxFacts}
	for _, opt := range opts {
		opt(st)
	}
	if err := st.EnsureVectorIndex(ctx, embeddingDim); err != nil {
		pool.Close()
		return nil, err
	}
	return st, nil
}

var _ store.Store = (*Store)(nil)

// Close closes the underlying database pool.
func (s *Store) Close() error {
	if s.pool != nil {
		s.pool.Close()
	}
	return nil
}

// Ping verifies connectivity to the underlying PostgreSQL pool.
func (s *Store) Ping(ctx context.Context) error {
	return s.pool.Ping(ctx)
}

// EnsureVectorIndex creates a partial HNSW cosine index for embeddingDim if 1 <= embeddingDim <= 2000.
func (s *Store) EnsureVectorIndex(ctx context.Context, embeddingDim int) error {
	if embeddingDim <= 0 || embeddingDim > 2000 {
		return nil
	}
	query := fmt.Sprintf(
		`CREATE INDEX IF NOT EXISTS idx_facts_embedding_hnsw_%d
		 ON facts USING hnsw ((embedding::vector(%d)) vector_cosine_ops)
		 WHERE embedding_dim = %d AND status = 'active'`,
		embeddingDim, embeddingDim, embeddingDim,
	)
	// Under the migration lock: concurrent CREATE INDEX IF NOT EXISTS calls on
	// the same name can still fail with a duplicate key in pg_class.
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("acquire connection for HNSW index: %w", err)
	}
	defer conn.Release()
	return withMigrationLock(ctx, conn.Conn(), func() error {
		if _, err := conn.Exec(ctx, query); err != nil {
			return fmt.Errorf("create HNSW index for dim %d: %w", embeddingDim, err)
		}
		return nil
	})
}

// factColumns selects a domain.Fact (without its embedding vector) from facts f
// joined with factJoins. scanFact reads the columns in this order.
const factColumns = `f.id, f.company_id, f.scope_type, f.team_id, f.unit_id, f.function_id,
		CASE f.scope_type
			WHEN 'team'     THEN COALESCE(t.slug, '')
			WHEN 'unit'     THEN COALESCE(u.slug, '')
			WHEN 'function' THEN COALESCE(fn.slug, '')
			ELSE COALESCE(co.slug, '')
		END AS scope_slug,
		f.content, f.summary, f.tags, f.metadata,
		f.source_session_id, f.source_agent, f.created_by, f.created_by_key,
		f.confidence, f.status, f.superseded_by, f.expires_at,
		f.embedding_model, f.embedding_dim, f.created_at, f.updated_at,
		f.sources, f.last_verified_at, f.last_verified_by, f.last_verified_agent, f.last_verified_commits,
		f.supersedes_fact_id, f.reviewed_at, f.reviewed_by_key`

// factJoins resolves the scope slug for factColumns.
const factJoins = `JOIN companies co ON co.id = f.company_id
		LEFT JOIN teams t ON t.id = f.team_id
		LEFT JOIN units u ON u.id = f.unit_id
		LEFT JOIN functions fn ON fn.id = f.function_id`

// maxQueryDim bounds the embedding dimension inlined into SQL as a literal.
const maxQueryDim = 16000

func (s *Store) InsertFact(ctx context.Context, nf domain.NewFact, supersedeID *uuid.UUID) (*domain.Fact, error) {
	return s.addFact(ctx, nf, supersedeID, domain.StatusActive)
}

func (s *Store) ProposeFact(ctx context.Context, nf domain.NewFact, supersedeID *uuid.UUID) (*domain.Fact, error) {
	return s.addFact(ctx, nf, supersedeID, domain.StatusProposed)
}

// addFact stores nf with the given status, active or proposed. An active fact
// supersedes supersedeID, if set, and a proposed one only names it.
func (s *Store) addFact(ctx context.Context, nf domain.NewFact, supersedeID *uuid.UUID, status domain.FactStatus) (*domain.Fact, error) {
	if nf.Scope.IsZero() || nf.Embedding.IsZero() {
		return nil, fmt.Errorf("fact needs a scope and an embedding: %w", domain.ErrInvalidInput)
	}
	metaBytes := []byte("{}")
	if nf.Metadata != nil {
		b, err := json.Marshal(nf.Metadata)
		if err != nil {
			return nil, fmt.Errorf("marshal metadata: %w", err)
		}
		metaBytes = b
	}
	tags := nf.Tags
	if tags == nil {
		tags = []string{}
	}
	sourceBytes := []byte("[]")
	if len(nf.Sources) > 0 {
		b, err := json.Marshal(nf.Sources)
		if err != nil {
			return nil, fmt.Errorf("marshal sources: %w", err)
		}
		sourceBytes = b
	}
	teamID, unitID, functionID := nf.Scope.Columns()

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var id uuid.UUID
	err = tx.QueryRow(ctx, `
		INSERT INTO facts (
			company_id, scope_type, team_id, unit_id, function_id,
			content, summary, tags, metadata,
			source_session_id, source_agent, created_by,
			confidence, status, expires_at,
			embedding, embedding_model, embedding_dim, sources, created_by_key
		) VALUES (
			$1, $2, $3, $4, $5,
			$6, $7, $8, $9,
			$10, $11, $12,
			$13, $20, $14,
			$15, $16, $17, $18, $19
		)
		RETURNING id
	`,
		nf.CompanyID, string(nf.Scope.Type()), teamID, unitID, functionID,
		nf.Content, nf.Summary, tags, metaBytes,
		nf.SourceSessionID, nf.SourceAgent, nf.CreatedBy,
		float32(nf.Confidence), nf.ExpiresAt,
		pgvector.NewVector(nf.Embedding.Vector()), nf.Embedding.Model(), nf.Embedding.Dim(), sourceBytes, nf.CreatedByKey,
		string(status),
	).Scan(&id)
	if err != nil {
		return nil, mapPGError(err)
	}

	if supersedeID != nil {
		// This comes after the INSERT, like the memory store's order: a bad
		// scope is reported before the target.
		if err := lockSupersedable(ctx, tx, nf.CompanyID, *supersedeID, nf.Scope); err != nil {
			return nil, err
		}
		if status == domain.StatusProposed {
			_, err = tx.Exec(ctx, `UPDATE facts SET supersedes_fact_id = $1 WHERE id = $2`, *supersedeID, id)
			err = mapPGError(err)
		} else {
			err = retire(ctx, tx, nf.CompanyID, *supersedeID, id)
		}
		if err != nil {
			return nil, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetFact(ctx, nf.CompanyID, id)
}

// lockSupersedable locks the fact id, so concurrent supersedes of it queue here
// and only the first finds it still active, and checks that a fact in newScope
// may supersede it.
func lockSupersedable(ctx context.Context, tx pgx.Tx, companyID, id uuid.UUID, newScope domain.Scope) error {
	var (
		status                     domain.FactStatus
		scopeType                  domain.ScopeType
		teamID, unitID, functionID *uuid.UUID
	)
	err := tx.QueryRow(ctx, `
		SELECT status, scope_type, team_id, unit_id, function_id
		FROM facts WHERE id = $1 AND company_id = $2 FOR UPDATE
	`, id, companyID).Scan(&status, &scopeType, &teamID, &unitID, &functionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("supersedes_fact_id %s: %w", id, domain.ErrNotFound)
	}
	if err != nil {
		return mapPGError(err)
	}
	scope, err := domain.ScopeFromColumns(scopeType, teamID, unitID, functionID)
	if err != nil {
		return fmt.Errorf("fact %s: %w", id, err)
	}
	return store.CheckSupersedable(id, scope, status, newScope)
}

// retire marks a fact that lockSupersedable passed as superseded by newID.
func retire(ctx context.Context, tx pgx.Tx, companyID, id, newID uuid.UUID) error {
	// The row is locked and active; the status guard is a backstop.
	tag, err := tx.Exec(ctx, `
		UPDATE facts
		SET status = 'superseded', superseded_by = $1, updated_at = now()
		WHERE id = $2 AND company_id = $3 AND status = 'active'
	`, newID, id, companyID)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("supersedes_fact_id %s is not active: %w", id, domain.ErrConflict)
	}
	return nil
}

func (s *Store) ReviewFact(ctx context.Context, companyID, id uuid.UUID, review store.Review) (*domain.Fact, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Lock the proposal, so the second of two reviews sees the first one's
	// decision. It is locked before the fact it replaces, and nothing locks a
	// proposal after an active fact, so reviews can't deadlock.
	if _, err := tx.Exec(ctx, `SELECT 1 FROM facts WHERE id = $1 AND company_id = $2 FOR UPDATE`, id, companyID); err != nil {
		return nil, mapPGError(err)
	}
	f, err := scanFact(tx.QueryRow(ctx, `SELECT `+factColumns+` FROM facts f `+factJoins+` WHERE f.id = $1 AND f.company_id = $2`, id, companyID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("fact %s: %w", id, domain.ErrNotFound)
	}
	if err != nil {
		return nil, mapPGError(err)
	}
	// clock_timestamp, unlike now, is read after any wait for the lock.
	var now time.Time
	if err := tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return nil, mapPGError(err)
	}
	expired := f.ExpiresAt != nil && !f.ExpiresAt.After(now)
	if err := store.CheckReviewable(id, f.Status, expired, review.Approve); err != nil {
		return nil, err
	}
	status := domain.StatusArchived
	if review.Approve {
		status = domain.StatusActive
		if f.Supersedes != nil {
			if err := lockSupersedable(ctx, tx, companyID, *f.Supersedes, f.Scope); err != nil {
				return nil, fmt.Errorf("fact %s cannot be approved: %w", id, err)
			}
			if err := retire(ctx, tx, companyID, *f.Supersedes, id); err != nil {
				return nil, err
			}
		}
	}
	if _, err := tx.Exec(ctx, `
		UPDATE facts
		SET status = $1, reviewed_at = $2, reviewed_by_key = $3, updated_at = $2
		WHERE id = $4
	`, string(status), now, review.ByKey, id); err != nil {
		return nil, mapPGError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetFact(ctx, companyID, id)
}

func (s *Store) ListProposals(ctx context.Context, companyID uuid.UUID, limit, offset int) ([]domain.Fact, error) {
	if limit <= 0 {
		limit = 50
	}
	return s.queryFacts(ctx, `SELECT `+factColumns+` FROM facts f `+factJoins+`
		WHERE f.company_id = $1 AND f.status = 'proposed' AND (f.expires_at IS NULL OR f.expires_at > now())
		ORDER BY f.created_at, f.id
		LIMIT $2 OFFSET $3`, companyID, limit, max(offset, 0))
}

func (s *Store) GetFact(ctx context.Context, companyID, id uuid.UUID) (*domain.Fact, error) {
	row := s.pool.QueryRow(ctx, `SELECT `+factColumns+` FROM facts f `+factJoins+` WHERE f.id = $1 AND f.company_id = $2`, id, companyID)
	f, err := scanFact(row)
	if err != nil {
		return nil, mapPGError(err)
	}
	return &f, nil
}

func (s *Store) ArchiveFact(ctx context.Context, companyID, id uuid.UUID) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Lock the fact, so a concurrent supersede of it either finishes first and
	// is seen here, or waits and then finds the fact archived.
	var status domain.FactStatus
	err = tx.QueryRow(ctx, `SELECT status FROM facts WHERE id = $1 AND company_id = $2 FOR UPDATE`, id, companyID).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("fact %s: %w", id, domain.ErrNotFound)
	}
	if err != nil {
		return mapPGError(err)
	}
	if err := store.CheckArchivable(id, status); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE facts
		SET status = 'archived', updated_at = now()
		WHERE id = $1 AND company_id = $2
	`, id, companyID); err != nil {
		return mapPGError(err)
	}
	return tx.Commit(ctx)
}

func (s *Store) VerifyFact(ctx context.Context, companyID, id uuid.UUID, v store.Verification) (*domain.Fact, error) {
	commits := v.Commits
	if commits == nil {
		commits = map[string]string{}
	}
	commitBytes, err := json.Marshal(commits)
	if err != nil {
		return nil, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Lock the fact, as ArchiveFact does, so one that is retired meanwhile is
	// seen as such.
	var (
		status     domain.FactStatus
		rawSources []byte
	)
	err = tx.QueryRow(ctx, `SELECT status, sources FROM facts WHERE id = $1 AND company_id = $2 FOR UPDATE`, id, companyID).Scan(&status, &rawSources)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("fact %s: %w", id, domain.ErrNotFound)
	}
	if err != nil {
		return nil, mapPGError(err)
	}
	// clock_timestamp, unlike now, is read after any wait for the lock. It is
	// read once, so a fact can't be verified after the moment it expired.
	var (
		checkedAt time.Time
		expiresAt *time.Time
	)
	if err := tx.QueryRow(ctx, `SELECT clock_timestamp(), expires_at FROM facts WHERE id = $1`, id).Scan(&checkedAt, &expiresAt); err != nil {
		return nil, mapPGError(err)
	}
	isExpired := expiresAt != nil && !expiresAt.After(checkedAt)
	var sources []domain.Source
	if err := json.Unmarshal(rawSources, &sources); err != nil {
		return nil, fmt.Errorf("fact %s sources: %w", id, err)
	}
	if err := store.CheckVerifiable(id, status, isExpired, sources, v.Commits); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE facts
		SET last_verified_at = $6, last_verified_by = $1, last_verified_agent = $2,
		    last_verified_commits = last_verified_commits || $3::jsonb
		WHERE id = $4 AND company_id = $5
	`, v.By, v.Agent, commitBytes, id, companyID, checkedAt); err != nil {
		return nil, mapPGError(err)
	}
	f, err := scanFact(tx.QueryRow(ctx, `SELECT `+factColumns+` FROM facts f `+factJoins+` WHERE f.id = $1`, id))
	if err != nil {
		return nil, mapPGError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &f, nil
}

func (s *Store) ListFacts(ctx context.Context, filter store.ListFilter) ([]domain.Fact, error) {
	status := filter.Status
	if status == "" {
		status = domain.StatusActive
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	offset := max(filter.Offset, 0)

	args := []any{filter.CompanyID, string(status)}
	conds := []string{"f.company_id = $1", "f.status = $2", "(f.expires_at IS NULL OR f.expires_at > now())"}
	cond, err := scopeCondition(filter.Scope, &args)
	if err != nil {
		return nil, err
	}
	conds = append(conds, cond)
	if filter.Tag != "" {
		args = append(args, []string{filter.Tag})
		conds = append(conds, fmt.Sprintf("f.tags @> $%d", len(args)))
	}
	args = append(args, limit, offset)

	query := fmt.Sprintf(`SELECT %s FROM facts f %s
		WHERE %s
		ORDER BY f.created_at DESC, f.id
		LIMIT $%d OFFSET $%d`,
		factColumns, factJoins, strings.Join(conds, " AND "), len(args)-1, len(args))
	return s.queryFacts(ctx, query, args...)
}

// queryFacts runs a query that selects factColumns.
func (s *Store) queryFacts(ctx context.Context, query string, args ...any) ([]domain.Fact, error) {
	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.Fact{}
	for rows.Next() {
		f, err := scanFact(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Store) Search(ctx context.Context, params store.SearchQuery) ([]domain.ScoredFact, error) {
	if len(params.Scopes) == 0 {
		return []domain.ScoredFact{}, nil
	}
	query, args, err := searchSQL(params, s.exactSearchMaxFacts)
	if err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.ScoredFact{}
	for rows.Next() {
		var sf domain.ScoredFact
		if err := scanFactInto(rows, &sf.Fact, &sf.Similarity, &sf.ScopeWeight, &sf.VerificationWeight, &sf.FinalScore); err != nil {
			return nil, err
		}
		out = append(out, sf)
	}
	return out, rows.Err()
}

// searchSQL builds the Search query: one candidates branch per scope,
// combined with UNION ALL, weighted, and ranked.
//
// An Exact query (dedup, ADR-0011) ranks every branch exactly: the scope's
// facts are gathered through the btree indexes in a MATERIALIZED CTE, which
// has no ORDER BY the HNSW index could serve, then ranked by exact distance.
// HNSW can miss matches (duplicate vectors split its graph into islands a
// search cannot leave), and dedup must not.
//
// Otherwise each branch picks its path at run time (ADR-0011):
//   - a scope with at most $5 matching facts (counted, capped at $5 + 1) is
//     ranked exactly;
//   - a larger scope takes its top $4 through the HNSW index (ADR-0007);
//   - if HNSW returns fewer than $4 rows, the scope has more than $5 >= that
//     many matches, so HNSW missed some: the branch falls back to exact.
//
// The path choice is a CASE over uncorrelated subqueries, so PostgreSQL runs it
// as a one-time filter and never executes the path that is not taken.
func searchSQL(params store.SearchQuery, exactMax int) (string, []any, error) {
	dim, err := queryDim(params.Query)
	if err != nil {
		return "", nil, err
	}
	status := params.Status
	if status == "" {
		status = domain.StatusActive
	}
	if !status.Valid() {
		return "", nil, fmt.Errorf("invalid status %q: %w", status, domain.ErrInvalidInput)
	}
	limit, perScopeLimit := params.Limits()

	args := []any{pgvector.NewVector(params.Query.Vector()), params.CompanyID, params.Query.Model(), perScopeLimit}
	if !params.Exact {
		// $5, the size threshold; only the guarded path references it, and
		// PostgreSQL rejects a parameter it cannot type. The count cap below
		// adds 1 to it in SQL; keep that within bigint.
		args = append(args, min(int64(exactMax), math.MaxInt64-1))
	}
	tagsCond := ""
	if len(params.Tags) > 0 {
		args = append(args, params.Tags)
		tagsCond = fmt.Sprintf("AND f.tags @> $%d", len(args))
	}

	ctes := make([]string, 0, 3*len(params.Scopes))
	branches := make([]string, 0, len(params.Scopes))
	for i, scope := range params.Scopes {
		cond, err := visibleInScopeCond(scope, status, dim, tagsCond, &args)
		if err != nil {
			return "", nil, err
		}
		ctes = append(ctes, fmt.Sprintf("exact_%d AS MATERIALIZED (%s)", i, exactCandidatesSQL(dim, cond)))
		if params.Exact {
			branches = append(branches, fmt.Sprintf(`(SELECT id, scope_type, similarity FROM exact_%d
			 ORDER BY similarity DESC, created_at DESC, id LIMIT $4)`, i))
			continue
		}
		ctes = append(ctes,
			fmt.Sprintf("size_%d AS (SELECT count(*) AS n FROM (SELECT 1 FROM facts f WHERE %s LIMIT $5::bigint + 1) s)", i, cond),
			fmt.Sprintf("ann_%d AS (%s LIMIT $4)", i, nearestSQL(dim, cond)),
		)
		useANN := fmt.Sprintf("CASE WHEN (SELECT n FROM size_%[1]d) > $5::bigint THEN (SELECT count(*) FROM ann_%[1]d) >= $4::bigint ELSE false END", i)
		branches = append(branches, fmt.Sprintf(`(SELECT id, scope_type, similarity FROM ann_%[1]d WHERE %[2]s)
			UNION ALL
			(SELECT id, scope_type, similarity FROM exact_%[1]d WHERE NOT (%[2]s)
			 ORDER BY similarity DESC, created_at DESC, id LIMIT $4)`, i, useANN))
	}

	w := params.Weights
	args = append(args, w.Team, w.Unit, w.Function, w.Company, params.MinSimilarity, params.UnverifiedWeight, limit)
	n := len(args)
	query := fmt.Sprintf(`
		WITH %s,
		candidates AS (
			%s
		),
		weighted AS (
			SELECT c.id, c.similarity,
			       CASE c.scope_type
			           WHEN 'team'     THEN $%d::double precision
			           WHEN 'unit'     THEN $%d::double precision
			           WHEN 'function' THEN $%d::double precision
			           ELSE                 $%d::double precision
			       END AS scope_weight
			FROM candidates c
			WHERE c.similarity >= $%d
		)
		SELECT %s, w.similarity, w.scope_weight, v.weight, (w.similarity * w.scope_weight * v.weight) AS final_score
		FROM weighted w
		JOIN facts f ON f.id = w.id
		CROSS JOIN LATERAL (SELECT CASE WHEN f.last_verified_at IS NULL THEN $%d::double precision ELSE 1 END AS weight) v
		%s
		ORDER BY final_score DESC, f.created_at DESC, f.id
		LIMIT $%d
	`, strings.Join(ctes, ",\n\t\t"), strings.Join(branches, "\n\t\t\tUNION ALL\n\t\t\t"), n-6, n-5, n-4, n-3, n-2, factColumns, n-1, factJoins, n)
	return query, args, nil
}

// visibleInScopeCond returns the WHERE condition for the unexpired facts in
// exactly scope with the given valid status and the query's model and dimension. It expects $2 = company
// ID and $3 = embedding model, and appends the scope's argument to args.
//
// The status and dimension are inlined as literals (never parameters) so the
// planner can match the partial HNSW index's predicate even under generic
// cached plans; see ADR-0007.
func visibleInScopeCond(scope domain.Scope, status domain.FactStatus, dim int, extraCond string, args *[]any) (string, error) {
	scopeCond, err := scopeCondition(scope, args)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`f.company_id = $2
			  AND f.status = '%s'
			  AND (f.expires_at IS NULL OR f.expires_at > now())
			  AND f.embedding_model = $3
			  AND f.embedding_dim = %d
			  AND %s
			  %s`, status, dim, scopeCond, extraCond), nil
}

// nearestSQL returns a SELECT of (id, scope_type, similarity) for the facts
// matching cond, nearest to the query vector ($1) first, with ties newest first
// and then by id, so the caller's LIMIT keeps the same facts the outer ordering
// would. This ORDER BY ... LIMIT is the shape the HNSW index serves; PostgreSQL
// adds an incremental sort for the tie-break. The caller appends the LIMIT.
func nearestSQL(dim int, cond string) string {
	return fmt.Sprintf(`SELECT f.id, f.scope_type, 1.0 - (f.embedding::vector(%[1]d) <=> $1::vector(%[1]d)) AS similarity
			FROM facts f
			WHERE %[2]s
			ORDER BY f.embedding::vector(%[1]d) <=> $1::vector(%[1]d), f.created_at DESC, f.id`, dim, cond)
}

// exactCandidatesSQL returns a SELECT of (id, scope_type, created_at,
// similarity) for every fact matching cond, unordered. Callers wrap it in a
// MATERIALIZED CTE and rank it there, so the HNSW index can never serve it.
func exactCandidatesSQL(dim int, cond string) string {
	return fmt.Sprintf(`SELECT f.id, f.scope_type, f.created_at, 1.0 - (f.embedding::vector(%[1]d) <=> $1::vector(%[1]d)) AS similarity
			FROM facts f
			WHERE %[2]s`, dim, cond)
}

// scopeCondition returns the SQL condition selecting facts in exactly scope,
// appending the scope's entity ID (if any) to args. It is the only place a
// domain.Scope is translated into facts columns.
func scopeCondition(scope domain.Scope, args *[]any) (string, error) {
	id, hasID := scope.EntityID()
	var column string
	switch scope.Type() {
	case domain.ScopeTeam:
		column = "team_id"
	case domain.ScopeUnit:
		column = "unit_id"
	case domain.ScopeFunction:
		column = "function_id"
	case domain.ScopeCompany:
		return "f.scope_type = 'company'", nil
	default:
		return "", fmt.Errorf("query needs a scope: %w", domain.ErrInvalidInput)
	}
	if !hasID {
		return "", fmt.Errorf("%s has no entity ID: %w", scope, domain.ErrInvalidInput)
	}
	*args = append(*args, id)
	return fmt.Sprintf("f.scope_type = '%s' AND f.%s = $%d", scope.Type(), column, len(*args)), nil
}

// supportsIterativeScan reports whether pgvector version v (such as "0.8.0")
// has hnsw.iterative_scan, which arrived in 0.8.0.
func supportsIterativeScan(v string) bool {
	var major, minor int
	if _, err := fmt.Sscanf(v, "%d.%d", &major, &minor); err != nil {
		return false
	}
	return major > 0 || minor >= 8
}

// queryDim validates a query embedding and returns its dimension for inlining into SQL.
func queryDim(q domain.Embedding) (int, error) {
	if q.IsZero() || q.Dim() > maxQueryDim {
		return 0, fmt.Errorf("query embedding with %d dimensions: %w", q.Dim(), domain.ErrInvalidInput)
	}
	return q.Dim(), nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanFact(row rowScanner) (domain.Fact, error) {
	var f domain.Fact
	err := scanFactInto(row, &f)
	return f, err
}

// scanFactInto scans factColumns into f, followed by any extra destinations.
func scanFactInto(row rowScanner, f *domain.Fact, extra ...any) error {
	var (
		scopeType                  domain.ScopeType
		teamID, unitID, functionID *uuid.UUID
		rawMeta                    []byte
		rawSources, rawCommits     []byte
		confidence                 float32
	)
	dest := []any{
		&f.ID, &f.CompanyID, &scopeType, &teamID, &unitID, &functionID,
		&f.ScopeSlug,
		&f.Content, &f.Summary, &f.Tags, &rawMeta,
		&f.SourceSessionID, &f.SourceAgent, &f.CreatedBy, &f.CreatedByKey,
		&confidence, &f.Status, &f.SupersededBy, &f.ExpiresAt,
		&f.EmbeddingModel, &f.EmbeddingDim, &f.CreatedAt, &f.UpdatedAt,
		&rawSources, &f.LastVerifiedAt, &f.LastVerifiedBy, &f.LastVerifiedAgent, &rawCommits,
		&f.Supersedes, &f.ReviewedAt, &f.ReviewedByKey,
	}
	if err := row.Scan(append(dest, extra...)...); err != nil {
		return err
	}
	scope, err := domain.ScopeFromColumns(scopeType, teamID, unitID, functionID)
	if err != nil {
		return fmt.Errorf("fact %s: %w", f.ID, err)
	}
	f.Scope = scope
	f.Confidence = domain.Confidence(confidence)
	if len(rawMeta) > 0 {
		if err := json.Unmarshal(rawMeta, &f.Metadata); err != nil {
			return fmt.Errorf("fact %s metadata: %w", f.ID, err)
		}
		if len(f.Metadata) == 0 {
			f.Metadata = nil
		}
	}
	if len(f.Tags) == 0 {
		f.Tags = nil
	}
	if err := json.Unmarshal(rawSources, &f.Sources); err != nil {
		return fmt.Errorf("fact %s sources: %w", f.ID, err)
	}
	if len(f.Sources) == 0 {
		f.Sources = nil
	}
	if err := json.Unmarshal(rawCommits, &f.LastVerifiedCommits); err != nil {
		return fmt.Errorf("fact %s last_verified_commits: %w", f.ID, err)
	}
	if len(f.LastVerifiedCommits) == 0 {
		f.LastVerifiedCommits = nil
	}
	return nil
}

func mapPGError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ErrNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return fmt.Errorf("%s: %w", pgErr.Detail, domain.ErrConflict)
		case "23503":
			return fmt.Errorf("%s: %w", pgErr.Detail, domain.ErrNotFound)
		case "23514", "22021":
			return fmt.Errorf("%s: %w", pgErr.Message, domain.ErrInvalidInput)
		}
	}
	return err
}
