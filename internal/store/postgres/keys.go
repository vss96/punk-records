package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/vss96/punk-records/internal/domain"
)

// keyColumns selects a domain.APIKey from api_keys k joined with keyJoins.
// scanKey reads the columns in this order.
const keyColumns = `k.id, k.name, k.role, k.company_id, COALESCE(co.slug, ''), k.team_id, COALESCE(t.slug, ''), k.created_at, k.revoked_at`

const keyJoins = `LEFT JOIN companies co ON co.id = k.company_id
		LEFT JOIN teams t ON t.id = k.team_id`

func (s *Store) CreateAPIKey(ctx context.Context, nk domain.NewAPIKey) (*domain.APIKey, error) {
	var companyID, teamID *uuid.UUID
	if nk.Role != domain.RoleAdmin {
		resolved, err := s.ResolveContext(ctx, domain.CallerContext{CompanySlug: nk.CompanySlug, TeamSlug: nk.TeamSlug})
		if err != nil {
			return nil, err
		}
		companyID = &resolved.CompanyID
		if resolved.Team != nil {
			teamID = &resolved.Team.ID
		}
	}
	// One statement, so no key is left behind whose secret the caller never got
	// because reading it back failed.
	k, err := scanKey(s.pool.QueryRow(ctx, `
		WITH k AS (
			INSERT INTO api_keys (name, role, company_id, team_id, secret_hash)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (name) DO NOTHING
			RETURNING *
		)
		SELECT `+keyColumns+` FROM k `+keyJoins,
		nk.Name, string(nk.Role), companyID, teamID, nk.SecretHash[:]))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("key name %q is already used: %w", nk.Name, domain.ErrConflict)
	}
	if err != nil {
		return nil, mapPGError(err)
	}
	return &k, nil
}

func (s *Store) ListAPIKeys(ctx context.Context) ([]domain.APIKey, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+keyColumns+` FROM api_keys k `+keyJoins+` ORDER BY k.name COLLATE "C"`)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.APIKey{}
	for rows.Next() {
		k, err := scanKey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (s *Store) FindAPIKey(ctx context.Context, hash domain.SecretHash) (*domain.APIKey, error) {
	k, err := scanKey(s.pool.QueryRow(ctx, `SELECT `+keyColumns+` FROM api_keys k `+keyJoins+`
		WHERE k.secret_hash = $1 AND k.revoked_at IS NULL`, hash[:]))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("api key: %w", domain.ErrNotFound)
	}
	if err != nil {
		return nil, mapPGError(err)
	}
	return &k, nil
}

func (s *Store) RevokeAPIKey(ctx context.Context, name string) (*domain.APIKey, error) {
	if _, err := s.pool.Exec(ctx, `UPDATE api_keys SET revoked_at = now() WHERE name = $1 AND revoked_at IS NULL`, name); err != nil {
		return nil, mapPGError(err)
	}
	return s.apiKeyByName(ctx, name)
}

// apiKeyByName reads one key, or ErrNotFound.
func (s *Store) apiKeyByName(ctx context.Context, name string) (*domain.APIKey, error) {
	k, err := scanKey(s.pool.QueryRow(ctx, `SELECT `+keyColumns+` FROM api_keys k `+keyJoins+` WHERE k.name = $1`, name))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("key %q: %w", name, domain.ErrNotFound)
	}
	if err != nil {
		return nil, mapPGError(err)
	}
	return &k, nil
}

func scanKey(row rowScanner) (domain.APIKey, error) {
	var (
		k                 domain.APIKey
		companyID, teamID *uuid.UUID
	)
	if err := row.Scan(&k.ID, &k.Name, &k.Role, &companyID, &k.CompanySlug, &teamID, &k.TeamSlug, &k.CreatedAt, &k.RevokedAt); err != nil {
		return domain.APIKey{}, err
	}
	if companyID != nil {
		k.CompanyID = *companyID
	}
	if teamID != nil {
		k.TeamID = *teamID
	}
	return k, nil
}
