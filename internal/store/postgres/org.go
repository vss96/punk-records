package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/store"
)

func (s *Store) UpsertCompany(ctx context.Context, slug, name string) (*domain.Company, error) {
	if err := store.RequireTrimmed(store.Req("company slug", &slug), store.Req("company name", &name)); err != nil {
		return nil, err
	}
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

// companyBySlug reads one company, or ErrNotFound.
func (s *Store) companyBySlug(ctx context.Context, slug string) (domain.Company, error) {
	var c domain.Company
	err := s.pool.QueryRow(ctx, `
		SELECT id, slug, name, created_at
		FROM companies
		WHERE slug = $1
	`, slug).Scan(&c.ID, &c.Slug, &c.Name, &c.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Company{}, fmt.Errorf("company %q: %w", slug, domain.ErrNotFound)
	}
	if err != nil {
		return domain.Company{}, mapPGError(err)
	}
	return c, nil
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

	out := []domain.Company{}
	for rows.Next() {
		var c domain.Company
		if err := rows.Scan(&c.ID, &c.Slug, &c.Name, &c.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) UpsertUnit(ctx context.Context, companySlug, slug, name string) (*domain.Unit, error) {
	if err := store.RequireTrimmed(store.Req("company slug", &companySlug), store.Req("unit slug", &slug), store.Req("unit name", &name)); err != nil {
		return nil, err
	}
	var u domain.Unit
	err := s.pool.QueryRow(ctx, `
		INSERT INTO units (company_id, slug, name)
		SELECT co.id, $2, $3 FROM companies co WHERE co.slug = $1
		ON CONFLICT (company_id, slug) DO UPDATE SET name = EXCLUDED.name
		RETURNING id, company_id, slug, name, created_at
	`, companySlug, slug, name).Scan(&u.ID, &u.CompanyID, &u.Slug, &u.Name, &u.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("company %q: %w", companySlug, domain.ErrNotFound)
	}
	if err != nil {
		return nil, mapPGError(err)
	}
	return &u, nil
}

func (s *Store) ListUnits(ctx context.Context, companySlug string) ([]domain.Unit, error) {
	co, err := s.companyForList(ctx, companySlug)
	if err != nil {
		return nil, err
	}
	return s.unitsOf(ctx, co.ID)
}

func (s *Store) unitsOf(ctx context.Context, companyID uuid.UUID) ([]domain.Unit, error) {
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

	out := []domain.Unit{}
	for rows.Next() {
		var u domain.Unit
		if err := rows.Scan(&u.ID, &u.CompanyID, &u.Slug, &u.Name, &u.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Store) UpsertTeam(ctx context.Context, companySlug, unitSlug, slug, name string) (*domain.Team, error) {
	if err := store.RequireTrimmed(store.Req("company slug", &companySlug), store.Req("unit slug", &unitSlug), store.Req("team slug", &slug), store.Req("team name", &name)); err != nil {
		return nil, err
	}
	var t domain.Team
	err := s.pool.QueryRow(ctx, `
		WITH target AS (
			SELECT co.id AS company_id, u.id AS unit_id, u.slug AS unit_slug
			FROM companies co
			JOIN units u ON u.company_id = co.id AND u.slug = $2
			WHERE co.slug = $1
		), upserted AS (
			INSERT INTO teams (company_id, unit_id, slug, name)
			SELECT company_id, unit_id, $3, $4 FROM target
			ON CONFLICT (company_id, slug) DO UPDATE
			SET unit_id = EXCLUDED.unit_id, name = EXCLUDED.name
			RETURNING id, company_id, unit_id, slug, name, created_at
		)
		SELECT up.id, up.company_id, up.unit_id, tg.unit_slug, up.slug, up.name, up.created_at
		FROM upserted up
		JOIN target tg ON tg.unit_id = up.unit_id
	`, companySlug, unitSlug, slug, name).Scan(&t.ID, &t.CompanyID, &t.UnitID, &t.UnitSlug, &t.Slug, &t.Name, &t.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("unit %q in company %q: %w", unitSlug, companySlug, domain.ErrNotFound)
	}
	if err != nil {
		return nil, mapPGError(err)
	}
	return &t, nil
}

func (s *Store) ListTeams(ctx context.Context, companySlug string) ([]domain.Team, error) {
	co, err := s.companyForList(ctx, companySlug)
	if err != nil {
		return nil, err
	}
	return s.teamsOf(ctx, co.ID)
}

func (s *Store) teamsOf(ctx context.Context, companyID uuid.UUID) ([]domain.Team, error) {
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

	out := []domain.Team{}
	for rows.Next() {
		var t domain.Team
		if err := rows.Scan(&t.ID, &t.CompanyID, &t.UnitID, &t.UnitSlug, &t.Slug, &t.Name, &t.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) UpsertFunction(ctx context.Context, companySlug, slug, name string) (*domain.Function, error) {
	if err := store.RequireTrimmed(store.Req("company slug", &companySlug), store.Req("function slug", &slug), store.Req("function name", &name)); err != nil {
		return nil, err
	}
	var fn domain.Function
	err := s.pool.QueryRow(ctx, `
		INSERT INTO functions (company_id, slug, name)
		SELECT co.id, $2, $3 FROM companies co WHERE co.slug = $1
		ON CONFLICT (company_id, slug) DO UPDATE SET name = EXCLUDED.name
		RETURNING id, company_id, slug, name, created_at
	`, companySlug, slug, name).Scan(&fn.ID, &fn.CompanyID, &fn.Slug, &fn.Name, &fn.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("company %q: %w", companySlug, domain.ErrNotFound)
	}
	if err != nil {
		return nil, mapPGError(err)
	}
	return &fn, nil
}

func (s *Store) ListFunctions(ctx context.Context, companySlug string) ([]domain.Function, error) {
	co, err := s.companyForList(ctx, companySlug)
	if err != nil {
		return nil, err
	}
	return s.functionsOf(ctx, co.ID)
}

func (s *Store) functionsOf(ctx context.Context, companyID uuid.UUID) ([]domain.Function, error) {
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

	out := []domain.Function{}
	for rows.Next() {
		var fn domain.Function
		if err := rows.Scan(&fn.ID, &fn.CompanyID, &fn.Slug, &fn.Name, &fn.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, fn)
	}
	return out, rows.Err()
}

func (s *Store) GetOrgHierarchy(ctx context.Context, companySlug string) (*domain.OrgHierarchy, error) {
	co, err := s.companyForList(ctx, companySlug)
	if err != nil {
		return nil, err
	}
	units, err := s.unitsOf(ctx, co.ID)
	if err != nil {
		return nil, err
	}
	teams, err := s.teamsOf(ctx, co.ID)
	if err != nil {
		return nil, err
	}
	funcs, err := s.functionsOf(ctx, co.ID)
	if err != nil {
		return nil, err
	}
	return &domain.OrgHierarchy{Company: co, Units: units, Teams: teams, Functions: funcs}, nil
}

// companyForList trims and requires companySlug, then reads its company.
func (s *Store) companyForList(ctx context.Context, companySlug string) (domain.Company, error) {
	if err := store.RequireTrimmed(store.Req("company slug", &companySlug)); err != nil {
		return domain.Company{}, err
	}
	return s.companyBySlug(ctx, companySlug)
}

// ResolveContext resolves company, team (with its unit), unit, and function
// slugs in one query. A slug that matches nothing comes back as NULL columns,
// which are then told apart from "not asked for" by the caller's own slugs.
func (s *Store) ResolveContext(ctx context.Context, caller domain.CallerContext) (domain.ResolvedContext, error) {
	companySlug, teamSlug, unitSlug, funcSlug := caller.CompanySlug, caller.TeamSlug, caller.UnitSlug, caller.FunctionSlug
	if err := store.RequireTrimmed(store.Req("company slug", &companySlug)); err != nil {
		return domain.ResolvedContext{}, err
	}
	if err := store.TrimOptional(
		store.Opt("team slug", &teamSlug),
		store.Opt("unit slug", &unitSlug),
		store.Opt("function slug", &funcSlug),
	); err != nil {
		return domain.ResolvedContext{}, err
	}

	var (
		coID                         uuid.UUID
		coSlug                       string
		teamID, teamUnitID, unitID   *uuid.UUID
		fnID                         *uuid.UUID
		teamSlugOut, teamUnitSlugOut *string
		unitSlugOut, fnSlugOut       *string
	)
	err := s.pool.QueryRow(ctx, `
		SELECT co.id, co.slug,
		       t.id, t.slug, tu.id, tu.slug,
		       u.id, u.slug,
		       fn.id, fn.slug
		FROM companies co
		LEFT JOIN teams t ON t.company_id = co.id AND t.slug = NULLIF($2::text, '')
		LEFT JOIN units tu ON tu.id = t.unit_id
		LEFT JOIN units u ON u.company_id = co.id AND u.slug = NULLIF($3::text, '')
		LEFT JOIN functions fn ON fn.company_id = co.id AND fn.slug = NULLIF($4::text, '')
		WHERE co.slug = $1
	`, companySlug, teamSlug, unitSlug, funcSlug).Scan(
		&coID, &coSlug,
		&teamID, &teamSlugOut, &teamUnitID, &teamUnitSlugOut,
		&unitID, &unitSlugOut,
		&fnID, &fnSlugOut,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ResolvedContext{}, fmt.Errorf("company %q: %w", companySlug, domain.ErrNotFound)
	}
	if err != nil {
		return domain.ResolvedContext{}, mapPGError(err)
	}

	res := domain.ResolvedContext{CompanyID: coID, CompanySlug: coSlug}
	if teamSlug != "" {
		if teamID == nil {
			return domain.ResolvedContext{}, fmt.Errorf("team %q: %w", teamSlug, domain.ErrNotFound)
		}
		if err := store.CheckTeamUnit(*teamSlugOut, *teamUnitSlugOut, unitSlug); err != nil {
			return domain.ResolvedContext{}, err
		}
		res.Team = &domain.OrgRef{ID: *teamID, Slug: *teamSlugOut}
		res.Unit = &domain.OrgRef{ID: *teamUnitID, Slug: *teamUnitSlugOut}
	} else if unitSlug != "" {
		if unitID == nil {
			return domain.ResolvedContext{}, fmt.Errorf("unit %q: %w", unitSlug, domain.ErrNotFound)
		}
		res.Unit = &domain.OrgRef{ID: *unitID, Slug: *unitSlugOut}
	}
	if funcSlug != "" {
		if fnID == nil {
			return domain.ResolvedContext{}, fmt.Errorf("function %q: %w", funcSlug, domain.ErrNotFound)
		}
		res.Function = &domain.OrgRef{ID: *fnID, Slug: *fnSlugOut}
	}
	return res, nil
}
