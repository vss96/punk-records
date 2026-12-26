package memory

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/vss96/punk-records/internal/domain"
)

func (s *Store) ListOtherEmbeddings(_ context.Context, companyID uuid.UUID, model string, dim, limit int) ([]domain.Fact, int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	now := time.Now().UTC()
	out := []domain.Fact{}
	for _, rec := range s.facts {
		f := rec.fact
		searchable := f.Status == domain.StatusActive || f.Status == domain.StatusProposed
		if f.CompanyID == companyID && searchable && !expired(f, now) && (f.EmbeddingModel != model || f.EmbeddingDim != dim) {
			out = append(out, s.readLocked(f))
		}
	}
	slices.SortFunc(out, func(a, b domain.Fact) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return slices.Compare(a.ID[:], b.ID[:])
	})
	return out[:min(max(limit, 0), len(out))], len(out), nil
}

func (s *Store) SetEmbedding(_ context.Context, companyID, id uuid.UUID, emb domain.Embedding) error {
	if emb.IsZero() {
		return fmt.Errorf("fact needs an embedding: %w", domain.ErrInvalidInput)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.facts[id]
	if !ok || rec.fact.CompanyID != companyID {
		return fmt.Errorf("fact %s: %w", id, domain.ErrNotFound)
	}
	rec.emb = emb
	rec.fact.EmbeddingModel, rec.fact.EmbeddingDim = emb.Model(), emb.Dim()
	s.facts[id] = rec
	return nil
}
