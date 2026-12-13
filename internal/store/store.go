package store

import (
	"context"
	"math"

	"github.com/google/uuid"
	"github.com/vss96/punk-records/internal/domain"
)

// ListFilter selects facts in one company for ListFacts.
type ListFilter struct {
	CompanyID uuid.UUID
	// Scope restricts the listing to facts in exactly that scope. It is
	// required: a zero Scope is ErrInvalidInput.
	Scope  domain.Scope
	Tag    string
	Status domain.FactStatus
	Limit  int
	Offset int
}

// SimilarScopeQuery finds near-duplicate active facts inside one exact scope.
type SimilarScopeQuery struct {
	CompanyID     uuid.UUID
	Scope         domain.Scope
	Query         domain.Embedding
	MinSimilarity float64
	Limit         int
}

// CascadeSearchQuery runs a per-scope top-K vector search over each of Scopes
// and merges the results ranked by similarity * scope weight.
type CascadeSearchQuery struct {
	CompanyID     uuid.UUID
	Scopes        []domain.Scope
	Query         domain.Embedding
	Tags          []string
	MinSimilarity float64
	PerScopeLimit int
	Limit         int
	Weights       domain.ScopeWeights
}

// Limits returns the result limit and the per-scope candidate limit with
// defaults applied: 10 results, and twice the result limit per scope. The
// doubling saturates rather than overflowing.
func (q CascadeSearchQuery) Limits() (limit, perScope int) {
	limit = q.Limit
	if limit <= 0 {
		limit = 10
	}
	perScope = q.PerScopeLimit
	if perScope <= 0 {
		perScope = limit
		if limit <= math.MaxInt/2 {
			perScope = 2 * limit
		}
	}
	return limit, perScope
}

// Store abstracts persistence for organizational hierarchies and vector-indexed facts.
type Store interface {
	// Org hierarchy
	UpsertCompany(ctx context.Context, slug, name string) (*domain.Company, error)
	GetCompanyBySlug(ctx context.Context, slug string) (*domain.Company, error)
	ListCompanies(ctx context.Context) ([]domain.Company, error)

	UpsertUnit(ctx context.Context, companyID uuid.UUID, slug, name string) (*domain.Unit, error)
	GetUnitBySlug(ctx context.Context, companyID uuid.UUID, slug string) (*domain.Unit, error)
	ListUnits(ctx context.Context, companyID uuid.UUID) ([]domain.Unit, error)

	UpsertTeam(ctx context.Context, companyID, unitID uuid.UUID, slug, name string) (*domain.Team, error)
	GetTeamBySlug(ctx context.Context, companyID uuid.UUID, slug string) (*domain.Team, error)
	ListTeams(ctx context.Context, companyID uuid.UUID) ([]domain.Team, error)

	UpsertFunction(ctx context.Context, companyID uuid.UUID, slug, name string) (*domain.Function, error)
	GetFunctionBySlug(ctx context.Context, companyID uuid.UUID, slug string) (*domain.Function, error)
	ListFunctions(ctx context.Context, companyID uuid.UUID) ([]domain.Function, error)

	GetOrgHierarchy(ctx context.Context, companyID uuid.UUID) (*domain.OrgHierarchy, error)

	// Facts
	// InsertFact stores fact as active and, when supersedeID is set, marks that
	// fact of the same company superseded by the new one in the same transaction.
	InsertFact(ctx context.Context, fact domain.NewFact, supersedeID *uuid.UUID) (*domain.Fact, error)
	// GetFact and ArchiveFact see only facts of companyID: a fact of another
	// company is reported as ErrNotFound, exactly like a missing one.
	GetFact(ctx context.Context, companyID, id uuid.UUID) (*domain.Fact, error)
	ArchiveFact(ctx context.Context, companyID, id uuid.UUID) error
	ListFacts(ctx context.Context, filter ListFilter) ([]domain.Fact, error)
	FindSimilarInScope(ctx context.Context, params SimilarScopeQuery) ([]domain.ScoredFact, error)
	SearchCascade(ctx context.Context, params CascadeSearchQuery) ([]domain.ScoredFact, error)
}
