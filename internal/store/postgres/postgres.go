package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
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

// Store persists organizational hierarchies and fact embeddings in PostgreSQL + pgvector.
type Store struct {
	pool *pgxpool.Pool
}

// New runs migrations on a bootstrap connection (so the vector extension exists first),
// opens a pgxpool.Pool with pgvector type registration, and ensures an HNSW index when
// embeddingDim is between 1 and 2000.
func New(ctx context.Context, databaseURL string, embeddingDim int) (*Store, error) {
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
		// Enable pgvector 0.8+ iterative HNSW scanning so per-scope WHERE filters
		// are not starved by ef_search=40 when broader scopes have many closer vectors.
		// Ignore SQLSTATE 42704 (undefined_object) for compatibility with pgvector < 0.8.
		if _, err := conn.Exec(ctx, "SET hnsw.iterative_scan = 'relaxed_order'"); err != nil {
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "42704" {
				return fmt.Errorf("enable hnsw.iterative_scan: %w", err)
			}
		}
		return nil
	}

	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		return nil, fmt.Errorf("create pgx pool: %w", err)
	}

	st := &Store{pool: pool}
	if err := st.EnsureVectorIndex(ctx, embeddingDim); err != nil {
		pool.Close()
		return nil, err
	}
	return st, nil
}

// Close closes the underlying database pool.
func (s *Store) Close() {
	if s.pool != nil {
		s.pool.Close()
	}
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
	if _, err := s.pool.Exec(ctx, query); err != nil {
		return fmt.Errorf("create HNSW index for dim %d: %w", embeddingDim, err)
	}
	return nil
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

func (s *Store) InsertFact(ctx context.Context, fact *domain.Fact, supersedeID *uuid.UUID) (*domain.Fact, error) {
	metaBytes := []byte("{}")
	if fact.Metadata != nil {
		b, err := json.Marshal(fact.Metadata)
		if err != nil {
			return nil, fmt.Errorf("marshal metadata: %w", err)
		}
		metaBytes = b
	}
	tags := fact.Tags
	if tags == nil {
		tags = []string{}
	}
	status := fact.Status
	if status == "" {
		status = domain.StatusActive
	}
	confidence := fact.Confidence
	if confidence == 0 {
		confidence = 1.0
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var inserted domain.Fact
	var rawMeta []byte
	var vec pgvector.Vector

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
			$13, $14, $15,
			$16, $17, $18
		)
		RETURNING id, company_id, scope_type, team_id, unit_id, function_id,
		          content, summary, tags, metadata,
		          source_session_id, source_agent, created_by,
		          confidence, status, superseded_by, expires_at,
		          embedding, embedding_model, embedding_dim, created_at, updated_at
	`,
		fact.CompanyID, string(fact.ScopeType), fact.TeamID, fact.UnitID, fact.FunctionID,
		fact.Content, fact.Summary, tags, metaBytes,
		fact.SourceSessionID, fact.SourceAgent, fact.CreatedBy,
		confidence, string(status), fact.ExpiresAt,
		pgvector.NewVector(fact.Embedding), fact.EmbeddingModel, fact.EmbeddingDim,
	).Scan(
		&inserted.ID, &inserted.CompanyID, &inserted.ScopeType, &inserted.TeamID, &inserted.UnitID, &inserted.FunctionID,
		&inserted.Content, &inserted.Summary, &inserted.Tags, &rawMeta,
		&inserted.SourceSessionID, &inserted.SourceAgent, &inserted.CreatedBy,
		&inserted.Confidence, &inserted.Status, &inserted.SupersededBy, &inserted.ExpiresAt,
		&vec, &inserted.EmbeddingModel, &inserted.EmbeddingDim, &inserted.CreatedAt, &inserted.UpdatedAt,
	)
	if err != nil {
		return nil, mapPGError(err)
	}
	inserted.Embedding = vec.Slice()
	if len(rawMeta) > 0 {
		_ = json.Unmarshal(rawMeta, &inserted.Metadata)
	}

	if supersedeID != nil {
		tag, err := tx.Exec(ctx, `
			UPDATE facts
			SET status = 'superseded', superseded_by = $1, updated_at = now()
			WHERE id = $2 AND company_id = $3
		`, inserted.ID, *supersedeID, inserted.CompanyID)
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
	return s.GetFact(ctx, inserted.ID)
}

func (s *Store) GetFact(ctx context.Context, id uuid.UUID) (*domain.Fact, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT f.id, f.company_id, f.scope_type, f.team_id, f.unit_id, f.function_id,
		       CASE f.scope_type
		           WHEN 'team'     THEN COALESCE(t.slug, '')
		           WHEN 'unit'     THEN COALESCE(u.slug, '')
		           WHEN 'function' THEN COALESCE(fn.slug, '')
		           ELSE COALESCE(co.slug, '')
		       END AS scope_slug,
		       f.content, f.summary, f.tags, f.metadata,
		       f.source_session_id, f.source_agent, f.created_by,
		       f.confidence, f.status, f.superseded_by, f.expires_at,
		       f.embedding, f.embedding_model, f.embedding_dim, f.created_at, f.updated_at
		FROM facts f
		JOIN companies co ON co.id = f.company_id
		LEFT JOIN teams t ON t.id = f.team_id
		LEFT JOIN units u ON u.id = f.unit_id
		LEFT JOIN functions fn ON fn.id = f.function_id
		WHERE f.id = $1
	`, id)

	f, err := scanFact(row)
	if err != nil {
		return nil, mapPGError(err)
	}
	return &f, nil
}

func (s *Store) ArchiveFact(ctx context.Context, id uuid.UUID) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE facts
		SET status = 'archived', updated_at = now()
		WHERE id = $1
	`, id)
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
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}

	args := []any{filter.CompanyID, string(status)}
	var conds []string
	conds = append(conds, "f.company_id = $1", "f.status = $2", "(f.expires_at IS NULL OR f.expires_at > now())")

	if filter.ScopeType != "" {
		args = append(args, string(filter.ScopeType))
		conds = append(conds, fmt.Sprintf("f.scope_type = $%d", len(args)))
		switch filter.ScopeType {
		case domain.ScopeTeam:
			if filter.TeamID == nil {
				return nil, fmt.Errorf("team_id required for team scope list: %w", domain.ErrInvalidInput)
			}
			args = append(args, *filter.TeamID)
			conds = append(conds, fmt.Sprintf("f.team_id = $%d", len(args)))
		case domain.ScopeUnit:
			if filter.UnitID == nil {
				return nil, fmt.Errorf("unit_id required for unit scope list: %w", domain.ErrInvalidInput)
			}
			args = append(args, *filter.UnitID)
			conds = append(conds, fmt.Sprintf("f.unit_id = $%d", len(args)))
		case domain.ScopeFunction:
			if filter.FunctionID == nil {
				return nil, fmt.Errorf("function_id required for function scope list: %w", domain.ErrInvalidInput)
			}
			args = append(args, *filter.FunctionID)
			conds = append(conds, fmt.Sprintf("f.function_id = $%d", len(args)))
		}
	}
	if filter.Tag != "" {
		args = append(args, []string{filter.Tag})
		conds = append(conds, fmt.Sprintf("f.tags @> $%d", len(args)))
	}

	args = append(args, limit, offset)
	limitIdx := len(args) - 1
	offsetIdx := len(args)

	query := fmt.Sprintf(`
		SELECT f.id, f.company_id, f.scope_type, f.team_id, f.unit_id, f.function_id,
		       CASE f.scope_type
		           WHEN 'team'     THEN COALESCE(t.slug, '')
		           WHEN 'unit'     THEN COALESCE(u.slug, '')
		           WHEN 'function' THEN COALESCE(fn.slug, '')
		           ELSE COALESCE(co.slug, '')
		       END AS scope_slug,
		       f.content, f.summary, f.tags, f.metadata,
		       f.source_session_id, f.source_agent, f.created_by,
		       f.confidence, f.status, f.superseded_by, f.expires_at,
		       f.embedding, f.embedding_model, f.embedding_dim, f.created_at, f.updated_at
		FROM facts f
		JOIN companies co ON co.id = f.company_id
		LEFT JOIN teams t ON t.id = f.team_id
		LEFT JOIN units u ON u.id = f.unit_id
		LEFT JOIN functions fn ON fn.id = f.function_id
		WHERE %s
		ORDER BY f.created_at DESC
		LIMIT $%d OFFSET $%d
	`, strings.Join(conds, " AND "), limitIdx, offsetIdx)

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	var out []domain.Fact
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
	if params.EmbeddingDim <= 0 || params.EmbeddingDim > 16000 {
		return nil, fmt.Errorf("invalid embedding_dim %d: %w", params.EmbeddingDim, domain.ErrInvalidInput)
	}
	limit := params.Limit
	if limit <= 0 {
		limit = 5
	}
	dimLiteral := strconv.Itoa(params.EmbeddingDim)

	args := []any{
		pgvector.NewVector(params.QueryEmbedding), // $1
		params.CompanyID,                        // $2
		params.EmbeddingModel,                   // $3
		string(params.ScopeType),                // $4
	}
	scopeCond := ""
	switch params.ScopeType {
	case domain.ScopeTeam:
		args = append(args, *params.TeamID)
		scopeCond = fmt.Sprintf("AND f.team_id = $%d", len(args))
	case domain.ScopeUnit:
		args = append(args, *params.UnitID)
		scopeCond = fmt.Sprintf("AND f.unit_id = $%d", len(args))
	case domain.ScopeFunction:
		args = append(args, *params.FunctionID)
		scopeCond = fmt.Sprintf("AND f.function_id = $%d", len(args))
	case domain.ScopeCompany:
		scopeCond = ""
	default:
		return nil, fmt.Errorf("unsupported scope_type %q: %w", params.ScopeType, domain.ErrInvalidInput)
	}
	args = append(args, params.MinSimilarity, limit)
	minSimIdx := len(args) - 1
	limitIdx := len(args)

	query := fmt.Sprintf(`
		WITH top_k AS (
			SELECT f.id, f.company_id, f.scope_type, f.team_id, f.unit_id, f.function_id,
			       f.content, f.summary, f.tags, f.metadata,
			       f.source_session_id, f.source_agent, f.created_by,
			       f.confidence, f.status, f.superseded_by, f.expires_at,
			       f.embedding, f.embedding_model, f.embedding_dim, f.created_at, f.updated_at,
			       1.0 - (f.embedding::vector(%s) <=> $1::vector(%s)) AS similarity
			FROM facts f
			WHERE f.company_id = $2
			  AND f.status = 'active'
			  AND (f.expires_at IS NULL OR f.expires_at > now())
			  AND f.embedding_model = $3
			  AND f.embedding_dim = %s
			  AND f.scope_type = $4
			  %s
			ORDER BY f.embedding::vector(%s) <=> $1::vector(%s)
			LIMIT $%d
		)
		SELECT k.id, k.company_id, k.scope_type, k.team_id, k.unit_id, k.function_id,
		       CASE k.scope_type
		           WHEN 'team'     THEN COALESCE(t.slug, '')
		           WHEN 'unit'     THEN COALESCE(u.slug, '')
		           WHEN 'function' THEN COALESCE(fn.slug, '')
		           ELSE COALESCE(co.slug, '')
		       END AS scope_slug,
		       k.content, k.summary, k.tags, k.metadata,
		       k.source_session_id, k.source_agent, k.created_by,
		       k.confidence, k.status, k.superseded_by, k.expires_at,
		       k.embedding, k.embedding_model, k.embedding_dim, k.created_at, k.updated_at,
		       k.similarity
		FROM top_k k
		JOIN companies co ON co.id = k.company_id
		LEFT JOIN teams t ON t.id = k.team_id
		LEFT JOIN units u ON u.id = k.unit_id
		LEFT JOIN functions fn ON fn.id = k.function_id
		WHERE k.similarity >= $%d
		ORDER BY k.similarity DESC
	`, dimLiteral, dimLiteral, dimLiteral, scopeCond, dimLiteral, dimLiteral, limitIdx, minSimIdx)

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	var out []domain.ScoredFact
	for rows.Next() {
		sf, err := scanScoredFactOnlySim(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sf)
	}
	return out, rows.Err()
}

func (s *Store) SearchCascade(ctx context.Context, params store.CascadeSearchQuery) ([]domain.ScoredFact, error) {
	if len(params.Targets) == 0 {
		return []domain.ScoredFact{}, nil
	}
	if params.EmbeddingDim <= 0 || params.EmbeddingDim > 16000 {
		return nil, fmt.Errorf("invalid embedding_dim %d: %w", params.EmbeddingDim, domain.ErrInvalidInput)
	}
	dimLiteral := strconv.Itoa(params.EmbeddingDim)

	perScopeLimit := params.PerScopeLimit
	if perScopeLimit <= 0 {
		perScopeLimit = params.Limit * 2
	}
	if perScopeLimit <= 0 {
		perScopeLimit = 20
	}
	limit := params.Limit
	if limit <= 0 {
		limit = 10
	}

	args := []any{
		pgvector.NewVector(params.QueryEmbedding), // $1
		params.CompanyID,                        // $2
		params.EmbeddingModel,                   // $3
		perScopeLimit,                           // $4
	}

	tagsClause := ""
	if len(params.Tags) > 0 {
		args = append(args, params.Tags)
		tagsClause = fmt.Sprintf("AND f.tags @> $%d", len(args))
	}

	branches := make([]string, 0, len(params.Targets))
	for _, target := range params.Targets {
		scopeFilter := ""
		switch target.ScopeType {
		case domain.ScopeTeam:
			if target.TeamID == nil {
				return nil, fmt.Errorf("team_id required in cascade target: %w", domain.ErrInvalidInput)
			}
			args = append(args, *target.TeamID)
			scopeFilter = fmt.Sprintf("AND f.scope_type = 'team' AND f.team_id = $%d", len(args))
		case domain.ScopeUnit:
			if target.UnitID == nil {
				return nil, fmt.Errorf("unit_id required in cascade target: %w", domain.ErrInvalidInput)
			}
			args = append(args, *target.UnitID)
			scopeFilter = fmt.Sprintf("AND f.scope_type = 'unit' AND f.unit_id = $%d", len(args))
		case domain.ScopeFunction:
			if target.FunctionID == nil {
				return nil, fmt.Errorf("function_id required in cascade target: %w", domain.ErrInvalidInput)
			}
			args = append(args, *target.FunctionID)
			scopeFilter = fmt.Sprintf("AND f.scope_type = 'function' AND f.function_id = $%d", len(args))
		case domain.ScopeCompany:
			scopeFilter = "AND f.scope_type = 'company'"
		default:
			return nil, fmt.Errorf("unknown scope_type %q: %w", target.ScopeType, domain.ErrInvalidInput)
		}

		branch := fmt.Sprintf(`(
			SELECT f.id, f.company_id, f.scope_type, f.team_id, f.unit_id, f.function_id,
			       f.content, f.summary, f.tags, f.metadata,
			       f.source_session_id, f.source_agent, f.created_by,
			       f.confidence, f.status, f.superseded_by, f.expires_at,
			       f.embedding, f.embedding_model, f.embedding_dim, f.created_at, f.updated_at,
			       1.0 - (f.embedding::vector(%s) <=> $1::vector(%s)) AS similarity
			FROM facts f
			WHERE f.company_id = $2
			  AND f.status = 'active'
			  AND (f.expires_at IS NULL OR f.expires_at > now())
			  AND f.embedding_model = $3
			  AND f.embedding_dim = %s
			  %s
			  %s
			ORDER BY f.embedding::vector(%s) <=> $1::vector(%s)
			LIMIT $4
		)`, dimLiteral, dimLiteral, dimLiteral, scopeFilter, tagsClause, dimLiteral, dimLiteral)
		branches = append(branches, branch)
	}

	args = append(args,
		params.Weights.Team,
		params.Weights.Unit,
		params.Weights.Function,
		params.Weights.Company,
		params.MinSimilarity,
		limit,
	)
	wTeamIdx := len(args) - 5
	wUnitIdx := len(args) - 4
	wFuncIdx := len(args) - 3
	wCompanyIdx := len(args) - 2
	minSimIdx := len(args) - 1
	limitIdx := len(args)

	query := fmt.Sprintf(`
		WITH candidates AS (
			%s
		),
		weighted AS (
			SELECT c.*,
			       CASE c.scope_type
			           WHEN 'team'     THEN $%d::double precision
			           WHEN 'unit'     THEN $%d::double precision
			           WHEN 'function' THEN $%d::double precision
			           ELSE                 $%d::double precision
			       END AS scope_weight
			FROM candidates c
			WHERE c.similarity >= $%d
		)
		SELECT w.id, w.company_id, w.scope_type, w.team_id, w.unit_id, w.function_id,
		       CASE w.scope_type
		           WHEN 'team'     THEN COALESCE(t.slug, '')
		           WHEN 'unit'     THEN COALESCE(u.slug, '')
		           WHEN 'function' THEN COALESCE(fn.slug, '')
		           ELSE COALESCE(co.slug, '')
		       END AS scope_slug,
		       w.content, w.summary, w.tags, w.metadata,
		       w.source_session_id, w.source_agent, w.created_by,
		       w.confidence, w.status, w.superseded_by, w.expires_at,
		       w.embedding, w.embedding_model, w.embedding_dim, w.created_at, w.updated_at,
		       w.similarity,
		       w.scope_weight,
		       (w.similarity * w.scope_weight) AS final_score
		FROM weighted w
		JOIN companies co ON co.id = w.company_id
		LEFT JOIN teams t ON t.id = w.team_id
		LEFT JOIN units u ON u.id = w.unit_id
		LEFT JOIN functions fn ON fn.id = w.function_id
		ORDER BY final_score DESC, w.created_at DESC
		LIMIT $%d
	`, strings.Join(branches, "\n\t\t\tUNION ALL\n"), wTeamIdx, wUnitIdx, wFuncIdx, wCompanyIdx, minSimIdx, limitIdx)

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	var out []domain.ScoredFact
	for rows.Next() {
		sf, err := scanScoredFact(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sf)
	}
	return out, rows.Err()
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanFact(row rowScanner) (domain.Fact, error) {
	var f domain.Fact
	var rawMeta []byte
	var vec pgvector.Vector
	err := row.Scan(
		&f.ID, &f.CompanyID, &f.ScopeType, &f.TeamID, &f.UnitID, &f.FunctionID,
		&f.ScopeSlug,
		&f.Content, &f.Summary, &f.Tags, &rawMeta,
		&f.SourceSessionID, &f.SourceAgent, &f.CreatedBy,
		&f.Confidence, &f.Status, &f.SupersededBy, &f.ExpiresAt,
		&vec, &f.EmbeddingModel, &f.EmbeddingDim, &f.CreatedAt, &f.UpdatedAt,
	)
	if err != nil {
		return domain.Fact{}, err
	}
	f.Embedding = vec.Slice()
	if len(rawMeta) > 0 {
		_ = json.Unmarshal(rawMeta, &f.Metadata)
	}
	return f, nil
}

func scanScoredFactOnlySim(row rowScanner) (domain.ScoredFact, error) {
	var f domain.Fact
	var rawMeta []byte
	var vec pgvector.Vector
	var sim float64
	err := row.Scan(
		&f.ID, &f.CompanyID, &f.ScopeType, &f.TeamID, &f.UnitID, &f.FunctionID,
		&f.ScopeSlug,
		&f.Content, &f.Summary, &f.Tags, &rawMeta,
		&f.SourceSessionID, &f.SourceAgent, &f.CreatedBy,
		&f.Confidence, &f.Status, &f.SupersededBy, &f.ExpiresAt,
		&vec, &f.EmbeddingModel, &f.EmbeddingDim, &f.CreatedAt, &f.UpdatedAt,
		&sim,
	)
	if err != nil {
		return domain.ScoredFact{}, err
	}
	f.Embedding = vec.Slice()
	if len(rawMeta) > 0 {
		_ = json.Unmarshal(rawMeta, &f.Metadata)
	}
	return domain.ScoredFact{
		Fact:        f,
		Similarity:  sim,
		ScopeWeight: 1.0,
		FinalScore:  sim,
	}, nil
}

func scanScoredFact(row rowScanner) (domain.ScoredFact, error) {
	var sf domain.ScoredFact
	var rawMeta []byte
	var vec pgvector.Vector
	err := row.Scan(
		&sf.Fact.ID, &sf.Fact.CompanyID, &sf.Fact.ScopeType, &sf.Fact.TeamID, &sf.Fact.UnitID, &sf.Fact.FunctionID,
		&sf.Fact.ScopeSlug,
		&sf.Fact.Content, &sf.Fact.Summary, &sf.Fact.Tags, &rawMeta,
		&sf.Fact.SourceSessionID, &sf.Fact.SourceAgent, &sf.Fact.CreatedBy,
		&sf.Fact.Confidence, &sf.Fact.Status, &sf.Fact.SupersededBy, &sf.Fact.ExpiresAt,
		&vec, &sf.Fact.EmbeddingModel, &sf.Fact.EmbeddingDim, &sf.Fact.CreatedAt, &sf.Fact.UpdatedAt,
		&sf.Similarity, &sf.ScopeWeight, &sf.FinalScore,
	)
	if err != nil {
		return domain.ScoredFact{}, err
	}
	sf.Fact.Embedding = vec.Slice()
	if len(rawMeta) > 0 {
		_ = json.Unmarshal(rawMeta, &sf.Fact.Metadata)
	}
	return sf, nil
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
