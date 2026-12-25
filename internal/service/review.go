package service

import (
	"context"

	"github.com/google/uuid"
	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/store"
)

// ListProposals lists the facts of the caller's company that wait for review,
// oldest first. Anyone in the company may read them.
func (s *Service) ListProposals(ctx context.Context, input domain.ListProposalsInput) ([]domain.Fact, error) {
	companyID, err := s.resolveCompany(ctx, input.Context)
	if err != nil {
		return nil, err
	}
	return s.store.ListProposals(ctx, companyID, clamp(input.Limit, defaultListLimit, maxListLimit), max(input.Offset, 0))
}

// ApproveFact publishes a fact that waits for review and retires the one it
// replaces, if any. It is ErrConflict if the fact doesn't wait for review, has
// expired, or replaces one that is no longer active.
func (s *Service) ApproveFact(ctx context.Context, caller domain.CallerContext, id uuid.UUID) (*domain.Fact, error) {
	return s.reviewFact(ctx, caller, id, true)
}

// RejectFact archives a fact that waits for review. It is ErrConflict if the
// fact doesn't.
func (s *Service) RejectFact(ctx context.Context, caller domain.CallerContext, id uuid.UUID) (*domain.Fact, error) {
	return s.reviewFact(ctx, caller, id, false)
}

func (s *Service) reviewFact(ctx context.Context, caller domain.CallerContext, id uuid.UUID, approve bool) (*domain.Fact, error) {
	companyID, err := s.resolveCompany(ctx, caller)
	if err != nil {
		return nil, err
	}
	if err := s.checkFact(ctx, companyID, id, s.principal.CheckChange); err != nil {
		return nil, err
	}
	return s.store.ReviewFact(ctx, companyID, id, store.Review{Approve: approve, ByKey: s.principal.KeyName})
}

func sameID(a, b *uuid.UUID) bool {
	return (a == nil) == (b == nil) && (a == nil || *a == *b)
}
