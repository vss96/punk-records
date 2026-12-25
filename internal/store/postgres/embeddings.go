package postgres

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/pgvector/pgvector-go"
	"github.com/vss96/punk-records/internal/domain"
)

func (s *Store) ListOtherEmbeddings(ctx context.Context, companyID uuid.UUID, model string, dim, limit int) ([]domain.Fact, int, error) {
	const cond = `f.company_id = $1 AND f.status IN ('active', 'proposed')
		AND (f.expires_at IS NULL OR f.expires_at > now())
		AND (f.embedding_model <> $2 OR f.embedding_dim <> $3)`
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM facts f WHERE `+cond, companyID, model, dim).Scan(&total); err != nil {
		return nil, 0, mapPGError(err)
	}
	facts, err := s.queryFacts(ctx, `SELECT `+factColumns+` FROM facts f `+factJoins+`
		WHERE `+cond+`
		ORDER BY f.created_at, f.id
		LIMIT $4`, companyID, model, dim, max(limit, 0))
	return facts, total, err
}

func (s *Store) SetEmbedding(ctx context.Context, companyID, id uuid.UUID, emb domain.Embedding) error {
	if emb.IsZero() {
		return fmt.Errorf("fact needs an embedding: %w", domain.ErrInvalidInput)
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE facts SET embedding = $1, embedding_model = $2, embedding_dim = $3
		WHERE id = $4 AND company_id = $5
	`, pgvector.NewVector(emb.Vector()), emb.Model(), emb.Dim(), id, companyID)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("fact %s: %w", id, domain.ErrNotFound)
	}
	return nil
}
