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

// SearchQuery runs a per-scope top-K vector search over each of Scopes and
// merges the results ranked by similarity * scope weight * verification weight.
// A search of one scope with uniform weights is the near-duplicate lookup: see SimilarInScopeQuery.
//
// Weights are used exactly as given: a zero weight scores that scope's facts
// zero rather than defaulting to anything.
//
// UnverifiedWeight multiplies the score of a fact that was never verified, and
// is also used exactly as given. Like the scope weights it ranks the candidates
// each scope contributes, which are chosen by similarity alone.
//
// Exact ranks every matching fact by exact distance, never through an
// approximate index. SimilarInScopeQuery sets it: dedup decides whether a
// write is a duplicate, so it must not miss a match (ADR-0011). Without it a
// store may use an approximate index for large scopes.
type SearchQuery struct {
	CompanyID     uuid.UUID
	Scopes        []domain.Scope
	Query         domain.Embedding
	Tags          []string
	MinSimilarity float64
	PerScopeLimit int
	Limit         int
	Weights       domain.ScopeWeights
	// UnverifiedWeight is 1 to ignore verification.
	UnverifiedWeight float64
	Exact            bool
	// Status is active if empty.
	Status domain.FactStatus
}

// Review is a maintainer's decision on a proposed fact.
type Review struct {
	Approve bool
	// ByKey names the key that decided. It is empty for PUNK_API_KEY.
	ByKey string
}

// Verification records who checked a fact and at which commits, keyed by repository.
type Verification struct {
	By      string
	Agent   string
	Commits map[string]string
}

// SimilarInScopeQuery builds the SearchQuery for the active facts most
// similar to query inside one exact scope, scored by plain similarity. It is
// always exact.
func SimilarInScopeQuery(companyID uuid.UUID, scope domain.Scope, query domain.Embedding, minSimilarity float64, limit int) SearchQuery {
	if limit <= 0 {
		limit = 5
	}
	return SearchQuery{
		CompanyID:        companyID,
		Scopes:           []domain.Scope{scope},
		Query:            query,
		MinSimilarity:    minSimilarity,
		PerScopeLimit:    limit,
		Limit:            limit,
		Weights:          domain.UniformScopeWeights(),
		UnverifiedWeight: 1,
		Exact:            true,
	}
}

// SimilarProposalsQuery is SimilarInScopeQuery over the facts that wait for review.
func SimilarProposalsQuery(companyID uuid.UUID, scope domain.Scope, query domain.Embedding, minSimilarity float64, limit int) SearchQuery {
	q := SimilarInScopeQuery(companyID, scope, query, minSimilarity, limit)
	q.Status = domain.StatusProposed
	return q
}

// Limits returns the result limit and the per-scope candidate limit with
// defaults applied: 10 results, and twice the result limit per scope. The
// doubling saturates rather than overflowing.
func (q SearchQuery) Limits() (limit, perScope int) {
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
//
// Org operations are keyed by slug. Slugs are trimmed; a blank required slug
// or name is ErrInvalidInput, and an unknown company, unit, team, or function
// is ErrNotFound. Returned slices are never nil on success.
type Store interface {
	// Org hierarchy
	UpsertCompany(ctx context.Context, slug, name string) (*domain.Company, error)
	ListCompanies(ctx context.Context) ([]domain.Company, error)

	UpsertUnit(ctx context.Context, companySlug, slug, name string) (*domain.Unit, error)
	ListUnits(ctx context.Context, companySlug string) ([]domain.Unit, error)

	// UpsertTeam creates the team under the named unit, or moves an existing team of that slug to it.
	UpsertTeam(ctx context.Context, companySlug, unitSlug, slug, name string) (*domain.Team, error)
	ListTeams(ctx context.Context, companySlug string) ([]domain.Team, error)

	UpsertFunction(ctx context.Context, companySlug, slug, name string) (*domain.Function, error)
	ListFunctions(ctx context.Context, companySlug string) ([]domain.Function, error)

	GetOrgHierarchy(ctx context.Context, companySlug string) (*domain.OrgHierarchy, error)

	// ResolveContext resolves the caller's slugs in one consistent read. The
	// company is required. A team brings its unit with it, and a unit slug
	// that disagrees with the team's unit is ErrInvalidInput.
	ResolveContext(ctx context.Context, caller domain.CallerContext) (domain.ResolvedContext, error)

	// Facts
	// InsertFact stores fact as active and, when supersedeID is set, marks that
	// fact of the same company superseded by the new one in the same transaction.
	// Only a fact in the new fact's exact scope can be superseded, else it is
	// ErrInvalidInput; and only an active one: a superseded or archived one is
	// ErrConflict (see CheckSupersedable), and of concurrent supersedes of one
	// fact exactly one succeeds. A failed supersede stores nothing.
	InsertFact(ctx context.Context, fact domain.NewFact, supersedeID *uuid.UUID) (*domain.Fact, error)
	// ProposeFact stores fact as proposed. supersedeID is recorded as the fact
	// it replaces once approved, under InsertFact's conditions, and is not
	// changed yet.
	ProposeFact(ctx context.Context, fact domain.NewFact, supersedeID *uuid.UUID) (*domain.Fact, error)
	// ReviewFact makes a proposed fact of companyID active or archived and
	// returns it. Approving it supersedes the fact it replaces in the same
	// transaction, and is ErrConflict if that one is no longer active. A fact
	// that isn't proposed is ErrConflict (see CheckReviewable), so of
	// concurrent reviews of one fact exactly one succeeds.
	ReviewFact(ctx context.Context, companyID, id uuid.UUID, review Review) (*domain.Fact, error)
	// ListProposals returns the unexpired facts of companyID, in any scope,
	// that wait for review, oldest first.
	ListProposals(ctx context.Context, companyID uuid.UUID, limit, offset int) ([]domain.Fact, error)
	// GetFact and ArchiveFact see only facts of companyID: a fact of another
	// company is reported as ErrNotFound, exactly like a missing one.
	// Archiving a superseded or proposed fact is ErrConflict (see CheckArchivable);
	// archiving an archived one again succeeds.
	GetFact(ctx context.Context, companyID, id uuid.UUID) (*domain.Fact, error)
	ArchiveFact(ctx context.Context, companyID, id uuid.UUID) error
	// VerifyFact records that a fact of companyID was checked now and still
	// holds, merging v's commits into the ones already recorded, and returns
	// it. UpdatedAt is left alone, since the fact itself did not change. Only
	// an active, unexpired fact can be verified, and only at commits of
	// repositories it cites (see CheckVerifiable).
	VerifyFact(ctx context.Context, companyID, id uuid.UUID, v Verification) (*domain.Fact, error)
	ListFacts(ctx context.Context, filter ListFilter) ([]domain.Fact, error)
	Search(ctx context.Context, query SearchQuery) ([]domain.ScoredFact, error)

	// ListOtherEmbeddings returns up to limit facts of companyID that a search
	// with this model and dimension misses, oldest first, and how many there are.
	// Only active and proposed, unexpired facts count: no search returns the rest.
	ListOtherEmbeddings(ctx context.Context, companyID uuid.UUID, model string, dim, limit int) ([]domain.Fact, int, error)
	// SetEmbedding replaces the embedding of a fact of companyID and nothing
	// else. UpdatedAt is left alone, since the fact itself did not change.
	SetEmbedding(ctx context.Context, companyID, id uuid.UUID, emb domain.Embedding) error

	// API keys (ADR-0021)
	// CreateAPIKey stores a new key. A name already used, even by a revoked
	// key, is ErrConflict, and an unknown company or team is ErrNotFound.
	CreateAPIKey(ctx context.Context, key domain.NewAPIKey) (*domain.APIKey, error)
	// ListAPIKeys returns every key, revoked ones included, by name.
	ListAPIKeys(ctx context.Context) ([]domain.APIKey, error)
	// FindAPIKey returns the key with the given secret. An unknown or revoked
	// one is ErrNotFound.
	FindAPIKey(ctx context.Context, hash domain.SecretHash) (*domain.APIKey, error)
	// RevokeAPIKey revokes the named key for good. Revoking it again changes nothing.
	RevokeAPIKey(ctx context.Context, name string) (*domain.APIKey, error)

	// Close releases the store's resources.
	Close() error
}
