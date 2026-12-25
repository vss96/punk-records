package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/vss96/punk-records/internal/domain"
)

// As returns s acting for p, so every operation follows what p may do
// (ADR-0021). A Service straight from New acts for a caller who may do
// everything.
func (s *Service) As(p domain.Principal) *Service {
	out := *s
	out.principal = p
	return &out
}

// Authenticate returns who holds the given key secret. An unknown or revoked
// key is ErrUnauthorized.
func (s *Service) Authenticate(ctx context.Context, secret string) (domain.Principal, error) {
	key, err := s.store.FindAPIKey(ctx, domain.HashSecret(secret))
	if errors.Is(err, domain.ErrNotFound) {
		return domain.Principal{}, domain.ErrUnauthorized
	}
	if err != nil {
		return domain.Principal{}, fmt.Errorf("look up api key: %w", err)
	}
	return key.Principal(), nil
}

// CreateKey creates a named API key and returns it with its secret, which is
// not stored. A member or maintainer key needs a company and team; an admin key
// takes neither.
func (s *Service) CreateKey(ctx context.Context, input domain.CreateKeyInput) (*domain.CreatedKey, error) {
	if err := s.principal.CheckAdmin(); err != nil {
		return nil, err
	}
	name, err := domain.ParseKeyName(input.Name)
	if err != nil {
		return nil, err
	}
	role, err := domain.ParseRole(input.Role)
	if err != nil {
		return nil, err
	}
	company, team := strings.TrimSpace(input.CompanySlug), strings.TrimSpace(input.TeamSlug)
	if role == domain.RoleAdmin && (company != "" || team != "") {
		return nil, fmt.Errorf("an admin key belongs to no company or team: %w", domain.ErrInvalidInput)
	}
	if role != domain.RoleAdmin && (company == "" || team == "") {
		return nil, fmt.Errorf("a %s key needs a company and a team: %w", role, domain.ErrInvalidInput)
	}
	secret := domain.NewSecret()
	key, err := s.store.CreateAPIKey(ctx, domain.NewAPIKey{
		Name:        name,
		Role:        role,
		CompanySlug: company,
		TeamSlug:    team,
		SecretHash:  domain.HashSecret(secret),
	})
	if err != nil {
		return nil, err
	}
	return &domain.CreatedKey{Key: *key, Secret: secret}, nil
}

// ListKeys lists every named API key, revoked ones included.
func (s *Service) ListKeys(ctx context.Context) ([]domain.APIKey, error) {
	if err := s.principal.CheckAdmin(); err != nil {
		return nil, err
	}
	return s.store.ListAPIKeys(ctx)
}

// RevokeKey revokes a named API key from its next request on.
func (s *Service) RevokeKey(ctx context.Context, name string) (*domain.APIKey, error) {
	if err := s.principal.CheckAdmin(); err != nil {
		return nil, err
	}
	name, err := domain.ParseKeyName(name)
	if err != nil {
		return nil, err
	}
	return s.store.RevokeAPIKey(ctx, name)
}

// confineCompany returns the company slug an org read may use.
func (s *Service) confineCompany(companySlug string) (string, error) {
	caller, err := s.principal.Confine(domain.CallerContext{CompanySlug: companySlug})
	return caller.CompanySlug, err
}

// checkFact applies check to the scope of a fact, given by ID. A fact never
// changes scope, so the answer still holds when the caller then acts on it.
func (s *Service) checkFact(ctx context.Context, companyID, id uuid.UUID, check func(domain.Scope) error) error {
	if s.principal.Role == domain.RoleAdmin {
		return nil
	}
	fact, err := s.store.GetFact(ctx, companyID, id)
	if err != nil {
		return err
	}
	return check(fact.Scope)
}
