package memory

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/vss96/punk-records/internal/domain"
)

// keyRecord is a stored API key plus the hash of its secret.
type keyRecord struct {
	key  domain.APIKey
	hash domain.SecretHash
}

func (s *Store) CreateAPIKey(_ context.Context, nk domain.NewAPIKey) (*domain.APIKey, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.keys[nk.Name]; ok {
		return nil, fmt.Errorf("key name %q is already used: %w", nk.Name, domain.ErrConflict)
	}
	k := domain.APIKey{ID: uuid.New(), Name: nk.Name, Role: nk.Role, CreatedAt: time.Now().UTC()}
	if nk.Role != domain.RoleAdmin {
		co, err := s.companyLocked(nk.CompanySlug)
		if err != nil {
			return nil, err
		}
		team, err := s.teamLocked(co.ID, nk.TeamSlug)
		if err != nil {
			return nil, err
		}
		k.CompanyID, k.CompanySlug, k.TeamID, k.TeamSlug = co.ID, co.Slug, team.ID, team.Slug
	}
	s.keys[k.Name] = keyRecord{key: k, hash: nk.SecretHash}
	return &k, nil
}

func (s *Store) ListAPIKeys(_ context.Context) ([]domain.APIKey, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]domain.APIKey, 0, len(s.keys))
	for _, name := range slices.Sorted(maps.Keys(s.keys)) {
		out = append(out, s.keys[name].key)
	}
	return out, nil
}

func (s *Store) FindAPIKey(_ context.Context, hash domain.SecretHash) (*domain.APIKey, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, rec := range s.keys {
		if rec.hash == hash && rec.key.RevokedAt == nil {
			k := rec.key
			return &k, nil
		}
	}
	return nil, fmt.Errorf("api key: %w", domain.ErrNotFound)
}

func (s *Store) RevokeAPIKey(_ context.Context, name string) (*domain.APIKey, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.keys[name]
	if !ok {
		return nil, fmt.Errorf("key %q: %w", name, domain.ErrNotFound)
	}
	if rec.key.RevokedAt == nil {
		now := time.Now().UTC()
		rec.key.RevokedAt = &now
		s.keys[name] = rec
	}
	return &rec.key, nil
}
