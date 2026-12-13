package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pgvector/pgvector-go"
	pgxvec "github.com/pgvector/pgvector-go/pgx"
	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/store"
)

// DefaultExactSearchMaxFacts is the scope size at or below which SearchCascade
// ranks a scope by exact distance instead of the HNSW index; see ADR-0011.
const DefaultExactSearchMaxFacts = 1000

// Store persists organizational hierarchies and fact embeddings in PostgreSQL + pgvector.
type Store struct {
	pool *pgxpool.Pool
	// exactSearchMaxFacts: SearchCascade scopes with at most this many
	// matching facts are searched exactly; larger ones use HNSW.
	exactSearchMaxFacts int
}

// Option configures a Store.
type Option func(*Store)

// WithExactSearchMaxFacts sets the scope size at or below which SearchCascade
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

// Ping checks that PostgreSQL is reachable through the pool; punkd uses it
// for GET /readyz.
func (s *Store) Ping(ctx context.Context) error {
	return s.pool.Ping(ctx)
}

// Close closes the underlying database pool.
func (s *Store) Close() {
	if s.pool != nil {
		s.pool.Close()
	}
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

func (s *Store) UpsertCompany(ctx context.Context, slug, name string) (*domain.Company, error) {
	var c domain.Company
	err := s.pool.QueryRow(ctx, `
		INSERT INTO companies (slug, name)
		VALUES ($1, $2)
		ON CONFLICT (slug) DO UPDATE SET name = EXCLUDED.name
		RETURNING id, slug, name, created_at
	`, slug, name).Scan(&c.ID, &c.Slug, &c.Name, &c.CreatedAt)
	if err != nil {
		return nil, mapPGError(err)
	}
	return &c, nil
}

func (s *Store) GetCompanyBySlug(ctx context.Context, slug string) (*domain.Company, error) {
	var c domain.Company
	err := s.pool.QueryRow(ctx, `
		SELECT id, slug, name, created_at
		FROM companies
		WHERE slug = $1
	`, slug).Scan(&c.ID, &c.Slug, &c.Name, &c.CreatedAt)
	if err != nil {
		return nil, mapPGError(err)
	}
	return &c, nil
}

func (s *Store) ListCompanies(ctx context.Context) ([]domain.Company, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, slug, name, created_at
		FROM companies
		ORDER BY slug ASC
	`)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	var out []domain.Company
	for rows.Next() {
		var c domain.Company
		if err := rows.Scan(&c.ID, &c.Slug, &c.Name, &c.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) UpsertUnit(ctx context.Context, companyID uuid.UUID, slug, name string) (*domain.Unit, error) {
	var u domain.Unit
	err := s.pool.QueryRow(ctx, `
		INSERT INTO units (company_id, slug, name)
		VALUES ($1, $2, $3)
		ON CONFLICT (company_id, slug) DO UPDATE SET name = EXCLUDED.name
		RETURNING id, company_id, slug, name, created_at
	`, companyID, slug, name).Scan(&u.ID, &u.CompanyID, &u.Slug, &u.Name, &u.CreatedAt)
	if err != nil {
		return nil, mapPGError(err)
	}
	return &u, nil
}

func (s *Store) GetUnitBySlug(ctx context.Context, companyID uuid.UUID, slug string) (*domain.Unit, error) {
	var u domain.Unit
	err := s.pool.QueryRow(ctx, `
		SELECT id, company_id, slug, name, created_at
		FROM units
		WHERE company_id = $1 AND slug = $2
	`, companyID, slug).Scan(&u.ID, &u.CompanyID, &u.Slug, &u.Name, &u.CreatedAt)
	if err != nil {
		return nil, mapPGError(err)
	}
	return &u, nil
}

func (s *Store) ListUnits(ctx context.Context, companyID uuid.UUID) ([]domain.Unit, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, company_id, slug, name, created_at
		FROM units
		WHERE company_id = $1
		ORDER BY slug ASC
	`, companyID)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	var out []domain.Unit
	for rows.Next() {
		var u domain.Unit
		if err := rows.Scan(&u.ID, &u.CompanyID, &u.Slug, &u.Name, &u.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Store) UpsertTeam(ctx context.Context, companyID, unitID uuid.UUID, slug, name string) (*domain.Team, error) {
	var t domain.Team
	err := s.pool.QueryRow(ctx, `
		WITH upserted AS (
			INSERT INTO teams (company_id, unit_id, slug, name)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (company_id, slug) DO UPDATE
			SET unit_id = EXCLUDED.unit_id, name = EXCLUDED.name
			RETURNING id, company_id, unit_id, slug, name, created_at
		)
		SELECT up.id, up.company_id, up.unit_id, u.slug, up.slug, up.name, up.created_at
		FROM upserted up
		JOIN units u ON u.id = up.unit_id
	`, companyID, unitID, slug, name).Scan(&t.ID, &t.CompanyID, &t.UnitID, &t.UnitSlug, &t.Slug, &t.Name, &t.CreatedAt)
	if err != nil {
		return nil, mapPGError(err)
	}
	return &t, nil
}

func (s *Store) GetTeamBySlug(ctx context.Context, companyID uuid.UUID, slug string) (*domain.Team, error) {
	var t domain.Team
	err := s.pool.QueryRow(ctx, `
		SELECT t.id, t.company_id, t.unit_id, u.slug, t.slug, t.name, t.created_at
		FROM teams t
		JOIN units u ON u.id = t.unit_id
		WHERE t.company_id = $1 AND t.slug = $2
	`, companyID, slug).Scan(&t.ID, &t.CompanyID, &t.UnitID, &t.UnitSlug, &t.Slug, &t.Name, &t.CreatedAt)
	if err != nil {
		return nil, mapPGError(err)
	}
	return &t, nil
}

func (s *Store) ListTeams(ctx context.Context, companyID uuid.UUID) ([]domain.Team, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT t.id, t.company_id, t.unit_id, u.slug, t.slug, t.name, t.created_at
		FROM teams t
		JOIN units u ON u.id = t.unit_id
		WHERE t.company_id = $1
		ORDER BY t.slug ASC
	`, companyID)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	var out []domain.Team
	for rows.Next() {
		var t domain.Team
		if err := rows.Scan(&t.ID, &t.CompanyID, &t.UnitID, &t.UnitSlug, &t.Slug, &t.Name, &t.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) UpsertFunction(ctx context.Context, companyID uuid.UUID, slug, name string) (*domain.Function, error) {
	var fn domain.Function
	err := s.pool.QueryRow(ctx, `
		INSERT INTO functions (company_id, slug, name)
		VALUES ($1, $2, $3)
		ON CONFLICT (company_id, slug) DO UPDATE SET name = EXCLUDED.name
		RETURNING id, company_id, slug, name, created_at
	`, companyID, slug, name).Scan(&fn.ID, &fn.CompanyID, &fn.Slug, &fn.Name, &fn.CreatedAt)
	if err != nil {
		return nil, mapPGError(err)
	}
	return &fn, nil
}

func (s *Store) GetFunctionBySlug(ctx context.Context, companyID uuid.UUID, slug string) (*domain.Function, error) {
	var fn domain.Function
	err := s.pool.QueryRow(ctx, `
		SELECT id, company_id, slug, name, created_at
		FROM functions
		WHERE company_id = $1 AND slug = $2
	`, companyID, slug).Scan(&fn.ID, &fn.CompanyID, &fn.Slug, &fn.Name, &fn.CreatedAt)
	if err != nil {
		return nil, mapPGError(err)
	}
	return &fn, nil
}

func (s *Store) ListFunctions(ctx context.Context, companyID uuid.UUID) ([]domain.Function, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, company_id, slug, name, created_at
		FROM functions
		WHERE company_id = $1
		ORDER BY slug ASC
	`, companyID)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	var out []domain.Function
	for rows.Next() {
		var fn domain.Function
		if err := rows.Scan(&fn.ID, &fn.CompanyID, &fn.Slug, &fn.Name, &fn.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, fn)
	}
	return out, rows.Err()
}

func (s *Store) GetOrgHierarchy(ctx context.Context, companyID uuid.UUID) (*domain.OrgHierarchy, error) {
	var c domain.Company
	err := s.pool.QueryRow(ctx, `
		SELECT id, slug, name, created_at
		FROM companies
		WHERE id = $1
	`, companyID).Scan(&c.ID, &c.Slug, &c.Name, &c.CreatedAt)
	if err != nil {
		return nil, mapPGError(err)
	}
	units, err := s.ListUnits(ctx, companyID)
	if err != nil {
		return nil, err
	}
	teams, err := s.ListTeams(ctx, companyID)
	if err != nil {
		return nil, err
	}
	funcs, err := s.ListFunctions(ctx, companyID)
	if err != nil {
		return nil, err
	}
	return &domain.OrgHierarchy{
		Company:   c,
		Units:     units,
		Teams:     teams,
		Functions: funcs,
	}, nil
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
		f.source_session_id, f.source_agent, f.created_by,
		f.confidence, f.status, f.superseded_by, f.expires_at,
		f.embedding_model, f.embedding_dim, f.created_at, f.updated_at`

// factJoins resolves the scope slug for factColumns.
const factJoins = `JOIN companies co ON co.id = f.company_id
		LEFT JOIN teams t ON t.id = f.team_id
		LEFT JOIN units u ON u.id = f.unit_id
		LEFT JOIN functions fn ON fn.id = f.function_id`

// maxQueryDim bounds the embedding dimension inlined into SQL as a literal.
const maxQueryDim = 16000

func (s *Store) InsertFact(ctx context.Context, nf domain.NewFact, supersedeID *uuid.UUID) (*domain.Fact, error) {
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
			embedding, embedding_model, embedding_dim
		) VALUES (
			$1, $2, $3, $4, $5,
			$6, $7, $8, $9,
			$10, $11, $12,
			$13, 'active', $14,
			$15, $16, $17
		)
		RETURNING id
	`,
		nf.CompanyID, string(nf.Scope.Type()), teamID, unitID, functionID,
		nf.Content, nf.Summary, tags, metaBytes,
		nf.SourceSessionID, nf.SourceAgent, nf.CreatedBy,
		float32(nf.Confidence), nf.ExpiresAt,
		pgvector.NewVector(nf.Embedding.Vector()), nf.Embedding.Model(), nf.Embedding.Dim(),
	).Scan(&id)
	if err != nil {
		return nil, mapPGError(err)
	}

	if supersedeID != nil {
		tag, err := tx.Exec(ctx, `
			UPDATE facts
			SET status = 'superseded', superseded_by = $1, updated_at = now()
			WHERE id = $2 AND company_id = $3
		`, id, *supersedeID, nf.CompanyID)
		if err != nil {
			return nil, mapPGError(err)
		}
		if tag.RowsAffected() == 0 {
			return nil, fmt.Errorf("supersedes_fact_id %s: %w", *supersedeID, domain.ErrNotFound)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetFact(ctx, nf.CompanyID, id)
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
	tag, err := s.pool.Exec(ctx, `
		UPDATE facts
		SET status = 'archived', updated_at = now()
		WHERE id = $1 AND company_id = $2
	`, id, companyID)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("fact %s: %w", id, domain.ErrNotFound)
	}
	return nil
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

func (s *Store) FindSimilarInScope(ctx context.Context, params store.SimilarScopeQuery) ([]domain.ScoredFact, error) {
	query, args, err := similarSQL(params)
	if err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	var out []domain.ScoredFact
	for rows.Next() {
		var sf domain.ScoredFact
		if err := scanFactInto(rows, &sf.Fact, &sf.Similarity); err != nil {
			return nil, err
		}
		sf.ScopeWeight = 1.0
		sf.FinalScore = sf.Similarity
		out = append(out, sf)
	}
	return out, rows.Err()
}

func (s *Store) SearchCascade(ctx context.Context, params store.CascadeSearchQuery) ([]domain.ScoredFact, error) {
	if len(params.Scopes) == 0 {
		return []domain.ScoredFact{}, nil
	}
	query, args, err := cascadeSQL(params, s.exactSearchMaxFacts)
	if err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	var out []domain.ScoredFact
	for rows.Next() {
		var sf domain.ScoredFact
		if err := scanFactInto(rows, &sf.Fact, &sf.Similarity, &sf.ScopeWeight, &sf.FinalScore); err != nil {
			return nil, err
		}
		out = append(out, sf)
	}
	return out, rows.Err()
}

// similarSQL builds the FindSimilarInScope query: the scope's most similar
// visible facts, then those at or above the similarity floor.
//
// It is always exact (ADR-0011). Dedup decides whether a write is a duplicate,
// so it must not miss a match, and the HNSW index can: with many identical
// vectors the graph splits into islands a search cannot leave. The scope's
// facts are gathered first through the btree indexes in a MATERIALIZED CTE,
// which has no ORDER BY the HNSW index could serve, then ranked by exact distance.
func similarSQL(params store.SimilarScopeQuery) (string, []any, error) {
	dim, err := queryDim(params.Query)
	if err != nil {
		return "", nil, err
	}
	limit := params.Limit
	if limit <= 0 {
		limit = 5
	}

	args := []any{pgvector.NewVector(params.Query.Vector()), params.CompanyID, params.Query.Model()}
	cond, err := visibleInScopeCond(params.Scope, dim, "", &args)
	if err != nil {
		return "", nil, err
	}
	args = append(args, limit, params.MinSimilarity)
	query := fmt.Sprintf(`
		WITH scope_facts AS MATERIALIZED (
			%s
		),
		top_k AS (
			SELECT id, similarity FROM scope_facts
			ORDER BY similarity DESC, created_at DESC, id
			LIMIT $%d
		)
		SELECT %s, k.similarity
		FROM top_k k
		JOIN facts f ON f.id = k.id
		%s
		WHERE k.similarity >= $%d
		ORDER BY k.similarity DESC, f.created_at DESC, f.id
	`, exactCandidatesSQL(dim, cond), len(args)-1, factColumns, factJoins, len(args))
	return query, args, nil
}

// cascadeSQL builds the SearchCascade query: one candidates branch per scope,
// combined with UNION ALL, weighted, and ranked.
//
// Each branch picks its path at run time (ADR-0011):
//   - a scope with at most $5 matching facts (counted, capped at $5 + 1) is
//     ranked exactly, as in similarSQL;
//   - a larger scope takes its top $4 through the HNSW index (ADR-0007);
//   - if HNSW returns fewer than $4 rows, the scope has more than $5 >= that
//     many matches, so HNSW missed some: the branch falls back to exact.
//
// The path choice is a CASE over uncorrelated subqueries, so PostgreSQL runs it
// as a one-time filter and never executes the path that is not taken.
func cascadeSQL(params store.CascadeSearchQuery, exactMax int) (string, []any, error) {
	dim, err := queryDim(params.Query)
	if err != nil {
		return "", nil, err
	}
	limit, perScopeLimit := params.Limits()

	// The count cap below adds 1 to $5 in SQL; keep that within bigint.
	exactCap := min(int64(exactMax), math.MaxInt64-1)
	args := []any{pgvector.NewVector(params.Query.Vector()), params.CompanyID, params.Query.Model(), perScopeLimit, exactCap}
	tagsCond := ""
	if len(params.Tags) > 0 {
		args = append(args, params.Tags)
		tagsCond = fmt.Sprintf("AND f.tags @> $%d", len(args))
	}

	ctes := make([]string, 0, 3*len(params.Scopes))
	branches := make([]string, 0, len(params.Scopes))
	for i, scope := range params.Scopes {
		cond, err := visibleInScopeCond(scope, dim, tagsCond, &args)
		if err != nil {
			return "", nil, err
		}
		ctes = append(ctes,
			fmt.Sprintf("size_%d AS (SELECT count(*) AS n FROM (SELECT 1 FROM facts f WHERE %s LIMIT $5::bigint + 1) s)", i, cond),
			fmt.Sprintf("ann_%d AS (%s LIMIT $4)", i, nearestSQL(dim, cond)),
			fmt.Sprintf("exact_%d AS MATERIALIZED (%s)", i, exactCandidatesSQL(dim, cond)),
		)
		useANN := fmt.Sprintf("CASE WHEN (SELECT n FROM size_%[1]d) > $5::bigint THEN (SELECT count(*) FROM ann_%[1]d) >= $4::bigint ELSE false END", i)
		branches = append(branches, fmt.Sprintf(`(SELECT id, scope_type, similarity FROM ann_%[1]d WHERE %[2]s)
			UNION ALL
			(SELECT id, scope_type, similarity FROM exact_%[1]d WHERE NOT (%[2]s)
			 ORDER BY similarity DESC, created_at DESC, id LIMIT $4)`, i, useANN))
	}

	w := params.Weights
	args = append(args, w.Team, w.Unit, w.Function, w.Company, params.MinSimilarity, limit)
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
		SELECT %s, w.similarity, w.scope_weight, (w.similarity * w.scope_weight) AS final_score
		FROM weighted w
		JOIN facts f ON f.id = w.id
		%s
		ORDER BY final_score DESC, f.created_at DESC, f.id
		LIMIT $%d
	`, strings.Join(ctes, ",\n\t\t"), strings.Join(branches, "\n\t\t\tUNION ALL\n\t\t\t"), n-5, n-4, n-3, n-2, n-1, factColumns, factJoins, n)
	return query, args, nil
}

// visibleInScopeCond returns the WHERE condition for the visible facts in
// exactly scope with the query's model and dimension. It expects $2 = company
// ID and $3 = embedding model, and appends the scope's argument to args.
//
// The dimension is inlined as a literal (never a parameter) so the planner can
// match the partial HNSW index's embedding_dim predicate even under generic
// cached plans; see ADR-0007.
func visibleInScopeCond(scope domain.Scope, dim int, extraCond string, args *[]any) (string, error) {
	scopeCond, err := scopeCondition(scope, args)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`f.company_id = $2
			  AND f.status = 'active'
			  AND (f.expires_at IS NULL OR f.expires_at > now())
			  AND f.embedding_model = $3
			  AND f.embedding_dim = %d
			  AND %s
			  %s`, dim, scopeCond, extraCond), nil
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
		confidence                 float32
	)
	dest := []any{
		&f.ID, &f.CompanyID, &scopeType, &teamID, &unitID, &functionID,
		&f.ScopeSlug,
		&f.Content, &f.Summary, &f.Tags, &rawMeta,
		&f.SourceSessionID, &f.SourceAgent, &f.CreatedBy,
		&confidence, &f.Status, &f.SupersededBy, &f.ExpiresAt,
		&f.EmbeddingModel, &f.EmbeddingDim, &f.CreatedAt, &f.UpdatedAt,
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
		case "23514":
			return fmt.Errorf("%s: %w", pgErr.Message, domain.ErrInvalidInput)
		}
	}
	return err
}
