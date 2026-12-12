package store

import (
	"context"

	"github.com/google/uuid"
	"github.com/vss96/punk-records/internal/domain"
)

// ListFilter specifies filters for listing facts in a store.
type ListFilter struct {
	CompanyID  uuid.UUID
	ScopeType  domain.ScopeType
	TeamID     *uuid.UUID
	UnitID     *uuid.UUID
	FunctionID *uuid.UUID
	Tag        string
	Status     domain.FactStatus
	Limit      int
	Offset     int
}

// SimilarScopeQuery queries near-duplicate active facts inside a single exact org scope.
type SimilarScopeQuery struct {
	CompanyID      uuid.UUID
	ScopeType      domain.ScopeType
	TeamID         *uuid.UUID
	UnitID         *uuid.UUID
	FunctionID     *uuid.UUID
	QueryEmbedding []float32
	EmbeddingModel string
	EmbeddingDim   int
	MinSimilarity  float64
	Limit          int
}

// ScopeTarget identifies one active scope branch in a cascade search.
type ScopeTarget struct {
	ScopeType  domain.ScopeType
	TeamID     *uuid.UUID
	UnitID     *uuid.UUID
	FunctionID *uuid.UUID
}

// CascadeSearchQuery executes a per-scope top-K vector search and combines results using scope weights.
type CascadeSearchQuery struct {
	CompanyID      uuid.UUID
	Targets        []ScopeTarget
	QueryEmbedding []float32
	EmbeddingModel string
	EmbeddingDim   int
	Tags           []string
	MinSimilarity  float64
	PerScopeLimit  int
	Limit          int
	Weights        domain.ScopeWeights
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
	InsertFact(ctx context.Context, fact *domain.Fact, supersedeID *uuid.UUID) (*domain.Fact, error)
	GetFact(ctx context.Context, id uuid.UUID) (*domain.Fact, error)
	ArchiveFact(ctx context.Context, id uuid.UUID) error
	ListFacts(ctx context.Context, filter ListFilter) ([]domain.Fact, error)
	FindSimilarInScope(ctx context.Context, params SimilarScopeQuery) ([]domain.ScoredFact, error)
	SearchCascade(ctx context.Context, params CascadeSearchQuery) ([]domain.ScoredFact, error)
}
