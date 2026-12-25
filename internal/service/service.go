package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/embedder"
	"github.com/vss96/punk-records/internal/store"
)

const (
	similarReportThreshold = 0.90
	// DedupThreshold is the similarity from which dedup_mode skip and supersede
	// treat an existing fact as the same one.
	DedupThreshold = 0.92
	// maxWaitingChecked is how many near-duplicates waiting for review a new
	// proposal is compared with.
	maxWaitingChecked = 20
	// DefaultMinSimilarity is the similarity a search result needs unless the caller says otherwise.
	DefaultMinSimilarity = 0.20
	defaultSearchLimit   = 10
	maxSearchLimit       = 100
	defaultListLimit     = 50
	maxListLimit         = 200
)

// Service orchestrates org hierarchy resolution, embedding generation, deduplication, and weighted cascade search.
type Service struct {
	store     store.Store
	embedder  embedder.Embedder
	principal domain.Principal // who the operations are for; see As
}

// New constructs a Service backed by st and emb.
func New(st store.Store, emb embedder.Embedder) *Service {
	return &Service{
		store:     st,
		embedder:  emb,
		principal: domain.Unauthenticated(),
	}
}

// UpsertCompany creates or updates a company.
func (s *Service) UpsertCompany(ctx context.Context, slug, name string) (*domain.Company, error) {
	if err := s.principal.CheckAdmin(); err != nil {
		return nil, err
	}
	return s.store.UpsertCompany(ctx, slug, name)
}

// ListCompanies lists the companies the caller can reach: all of them for an
// admin, or the one its key belongs to.
func (s *Service) ListCompanies(ctx context.Context) ([]domain.Company, error) {
	if s.principal.Role == domain.RoleAdmin {
		return s.store.ListCompanies(ctx)
	}
	own, err := s.confineCompany("")
	if err != nil {
		return nil, err
	}
	hierarchy, err := s.store.GetOrgHierarchy(ctx, own)
	if err != nil {
		return nil, err
	}
	return []domain.Company{hierarchy.Company}, nil
}

// UpsertUnit creates or updates a unit within a company.
func (s *Service) UpsertUnit(ctx context.Context, companySlug, slug, name string) (*domain.Unit, error) {
	if err := s.principal.CheckAdmin(); err != nil {
		return nil, err
	}
	return s.store.UpsertUnit(ctx, companySlug, slug, name)
}

// ListUnits lists units in a company.
func (s *Service) ListUnits(ctx context.Context, companySlug string) ([]domain.Unit, error) {
	companySlug, err := s.confineCompany(companySlug)
	if err != nil {
		return nil, err
	}
	return s.store.ListUnits(ctx, companySlug)
}

// UpsertTeam creates or updates a team under a unit in a company.
func (s *Service) UpsertTeam(ctx context.Context, companySlug, unitSlug, slug, name string) (*domain.Team, error) {
	if err := s.principal.CheckAdmin(); err != nil {
		return nil, err
	}
	return s.store.UpsertTeam(ctx, companySlug, unitSlug, slug, name)
}

// ListTeams lists teams in a company.
func (s *Service) ListTeams(ctx context.Context, companySlug string) ([]domain.Team, error) {
	companySlug, err := s.confineCompany(companySlug)
	if err != nil {
		return nil, err
	}
	return s.store.ListTeams(ctx, companySlug)
}

// UpsertFunction creates or updates a cross-cutting function in a company.
func (s *Service) UpsertFunction(ctx context.Context, companySlug, slug, name string) (*domain.Function, error) {
	if err := s.principal.CheckAdmin(); err != nil {
		return nil, err
	}
	return s.store.UpsertFunction(ctx, companySlug, slug, name)
}

// ListFunctions lists functions in a company.
func (s *Service) ListFunctions(ctx context.Context, companySlug string) ([]domain.Function, error) {
	companySlug, err := s.confineCompany(companySlug)
	if err != nil {
		return nil, err
	}
	return s.store.ListFunctions(ctx, companySlug)
}

// GetOrgHierarchy returns the complete matrix org hierarchy for a company.
func (s *Service) GetOrgHierarchy(ctx context.Context, companySlug string) (*domain.OrgHierarchy, error) {
	companySlug, err := s.confineCompany(companySlug)
	if err != nil {
		return nil, err
	}
	return s.store.GetOrgHierarchy(ctx, companySlug)
}

// StoreFact embeds and stores a fact in the caller's chosen org scope, handling
// near-duplicate detection and superseding. A fact the caller may only propose
// waits for review instead; if nearly the same one already does, that one is
// returned, whatever the dedup mode.
func (s *Service) StoreFact(ctx context.Context, input domain.StoreFactInput) (*domain.StoreFactResult, error) {
	p, err := s.prepareFact(ctx, input, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	emb, err := s.embedder.Embed(ctx, p.req.textToEmbed(), embedder.TaskDocument)
	if err != nil {
		return nil, err
	}
	return s.storePrepared(ctx, p, emb)
}

// preparedFact is a fact that passed every check that needs no embedding.
type preparedFact struct {
	input    domain.StoreFactInput
	req      storeFactRequest
	resolved domain.ResolvedContext
	scope    domain.Scope
	propose  bool // it must wait for review
}

// prepareFact checks input and that the caller may store it. now anchors its TTL.
func (s *Service) prepareFact(ctx context.Context, input domain.StoreFactInput, now time.Time) (preparedFact, error) {
	req, err := parseStoreFact(input, now)
	if err != nil {
		return preparedFact{}, err
	}
	caller, err := s.principal.Confine(input.Context)
	if err != nil {
		return preparedFact{}, err
	}
	resolved, err := s.store.ResolveContext(ctx, caller)
	if err != nil {
		return preparedFact{}, err
	}
	scope, err := targetScope(resolved, req.scopeType)
	if err != nil {
		return preparedFact{}, err
	}
	// A fact this one supersedes is in the same scope, so this covers it too.
	propose := s.principal.MustPropose(scope)
	if !propose {
		if err := s.principal.CheckChange(scope); err != nil {
			return preparedFact{}, err
		}
	}
	return preparedFact{input: input, req: req, resolved: resolved, scope: scope, propose: propose}, nil
}

// storePrepared stores p, embedded as emb, handling near-duplicates and superseding.
func (s *Service) storePrepared(ctx context.Context, p preparedFact, emb domain.Embedding) (*domain.StoreFactResult, error) {
	input, req, resolved, scope, propose := p.input, p.req, p.resolved, p.scope, p.propose
	similar, err := s.store.Search(ctx, store.SimilarInScopeQuery(resolved.CompanyID, scope, emb, similarReportThreshold, 5))
	if err != nil {
		return nil, err
	}

	supersedeID := input.SupersedesFactID
	autoPicked := false
	if supersedeID == nil && len(similar) > 0 && similar[0].Similarity >= DedupThreshold {
		switch req.dedupMode {
		case domain.DedupSkip:
			return &domain.StoreFactResult{
				Fact:            similar[0].Fact,
				Deduplicated:    true,
				SimilarExisting: similar,
			}, nil
		case domain.DedupSupersede:
			id := similar[0].Fact.ID
			supersedeID = &id
			autoPicked = true
		}
	}

	insert := s.store.InsertFact
	if propose {
		waiting, err := s.store.Search(ctx, store.SimilarProposalsQuery(resolved.CompanyID, scope, emb, DedupThreshold, maxWaitingChecked))
		if err != nil {
			return nil, err
		}
		for _, w := range waiting {
			// One that replaces another fact is another proposal.
			if sameID(w.Fact.Supersedes, supersedeID) {
				if supersedeID != nil {
					// It can't be approved any more if that fact was retired.
					old, err := s.store.GetFact(ctx, resolved.CompanyID, *supersedeID)
					if err != nil {
						return nil, err
					}
					if err := store.CheckSupersedable(old.ID, old.Scope, old.Status, scope); err != nil {
						return nil, err
					}
				}
				return &domain.StoreFactResult{Fact: w.Fact, Deduplicated: true, SimilarExisting: similar}, nil
			}
		}
		insert = s.store.ProposeFact
	}

	inserted, err := insert(ctx, domain.NewFact{
		CompanyID:       resolved.CompanyID,
		Scope:           scope,
		Content:         req.content,
		Summary:         req.summary,
		Tags:            req.tags,
		Metadata:        input.Metadata,
		SourceSessionID: strings.TrimSpace(input.Context.SessionID),
		SourceAgent:     strings.TrimSpace(input.Context.Agent),
		CreatedBy:       strings.TrimSpace(input.Context.User),
		CreatedByKey:    s.principal.KeyName,
		Confidence:      req.confidence,
		ExpiresAt:       req.expiresAt,
		Sources:         req.sources,
		Embedding:       emb,
	}, supersedeID)
	if autoPicked && errors.Is(err, domain.ErrConflict) {
		// The caller named no fact, so the store's "supersedes_fact_id"
		// wording would mislead. Only the search above ran outside the
		// transaction: another write retired the match after it.
		return nil, fmt.Errorf("near-duplicate fact %s, picked by dedup_mode supersede, was superseded or archived by another write before this one; search again or retry: %w",
			*supersedeID, domain.ErrConflict)
	}
	if err != nil {
		return nil, err
	}
	if propose {
		return &domain.StoreFactResult{Fact: *inserted, SimilarExisting: similar}, nil
	}
	return &domain.StoreFactResult{
		Fact:            *inserted,
		SupersededID:    supersedeID,
		SimilarExisting: similar,
	}, nil
}

// SearchFacts executes a weighted upward cascade semantic search across the caller's matrix org path.
func (s *Service) SearchFacts(ctx context.Context, input domain.SearchFactsInput) ([]domain.ScoredFact, error) {
	req, err := parseSearch(input)
	if err != nil {
		return nil, err
	}
	caller, err := s.principal.Confine(input.Context)
	if err != nil {
		return nil, err
	}
	resolved, err := s.store.ResolveContext(ctx, caller)
	if err != nil {
		return nil, err
	}
	scopes, err := cascadeScopes(resolved, input.TeamOnly, req.scopeTypes)
	if err != nil {
		return nil, err
	}

	q, err := s.embedder.Embed(ctx, req.query, embedder.TaskQuery)
	if err != nil {
		return nil, err
	}
	return s.store.Search(ctx, store.SearchQuery{
		CompanyID:        resolved.CompanyID,
		Scopes:           scopes,
		Query:            q,
		Tags:             req.tags,
		MinSimilarity:    req.minSimilarity,
		PerScopeLimit:    req.limit * 2,
		Limit:            req.limit,
		Weights:          req.weights,
		UnverifiedWeight: req.unverifiedWeight,
	})
}

// resolveCompany looks up the caller's company ID, which every fact operation requires.
func (s *Service) resolveCompany(ctx context.Context, caller domain.CallerContext) (uuid.UUID, error) {
	company, err := s.confineCompany(caller.CompanySlug)
	if err != nil {
		return uuid.Nil, err
	}
	resolved, err := s.store.ResolveContext(ctx, domain.CallerContext{CompanySlug: company})
	if err != nil {
		return uuid.Nil, err
	}
	return resolved.CompanyID, nil
}

// GetFact fetches a single fact of the caller's company by UUID. A fact of
// another company is reported as ErrNotFound, like a missing one. Only the
// company in the caller context is checked.
func (s *Service) GetFact(ctx context.Context, caller domain.CallerContext, id uuid.UUID) (*domain.Fact, error) {
	companyID, err := s.resolveCompany(ctx, caller)
	if err != nil {
		return nil, err
	}
	return s.store.GetFact(ctx, companyID, id)
}

// ArchiveFact marks a fact of the caller's company as archived so it no longer
// appears in searches. A fact of another company is reported as ErrNotFound,
// and a superseded one, which is already retired, as ErrConflict.
func (s *Service) ArchiveFact(ctx context.Context, caller domain.CallerContext, id uuid.UUID) error {
	companyID, err := s.resolveCompany(ctx, caller)
	if err != nil {
		return err
	}
	if err := s.checkFact(ctx, companyID, id, s.principal.CheckChange); err != nil {
		return err
	}
	return s.store.ArchiveFact(ctx, companyID, id)
}

// VerifyFact records that the caller checked a fact of their company and it
// still holds (ADR-0017). It is a claim by the caller: nothing here opens the
// fact's sources. A retired or expired fact is ErrConflict.
func (s *Service) VerifyFact(ctx context.Context, id uuid.UUID, input domain.VerifyFactInput) (*domain.Fact, error) {
	commits, err := domain.ParseCommits(input.Commits)
	if err != nil {
		return nil, err
	}
	companyID, err := s.resolveCompany(ctx, input.Context)
	if err != nil {
		return nil, err
	}
	if err := s.checkFact(ctx, companyID, id, s.principal.CheckVerify); err != nil {
		return nil, err
	}
	return s.store.VerifyFact(ctx, companyID, id, store.Verification{
		By:      strings.TrimSpace(input.Context.User),
		Agent:   strings.TrimSpace(input.Context.Agent),
		Commits: commits,
	})
}

// ListFacts lists active facts for a resolved caller context and optional scope filter.
func (s *Service) ListFacts(ctx context.Context, input domain.ListFactsInput) ([]domain.Fact, error) {
	req, err := parseListFacts(input)
	if err != nil {
		return nil, err
	}
	caller, err := s.principal.Confine(input.Context)
	if err != nil {
		return nil, err
	}
	resolved, err := s.store.ResolveContext(ctx, caller)
	if err != nil {
		return nil, err
	}
	scope, err := targetScope(resolved, req.scopeType)
	if err != nil {
		return nil, err
	}
	return s.store.ListFacts(ctx, store.ListFilter{
		CompanyID: resolved.CompanyID,
		Scope:     scope,
		Tag:       req.tag,
		Status:    domain.StatusActive,
		Limit:     req.limit,
		Offset:    req.offset,
	})
}

// targetScope is the one scope a store or a listing acts on: the caller's
// scope at level t, or the caller's team when t is empty. With no t and no
// team in context it is ErrInvalidInput, never "every scope".
func targetScope(resolved domain.ResolvedContext, t domain.ScopeType) (domain.Scope, error) {
	if t == "" {
		if resolved.Team == nil {
			return domain.Scope{}, fmt.Errorf("scope_type is required when no team is in context: %w", domain.ErrInvalidInput)
		}
		t = domain.ScopeTeam
	}
	return resolved.Scope(t)
}

// cascadeScopes picks the scopes a search covers: the caller's team alone when
// teamOnly, the explicitly requested scope types, or else the caller's whole path.
func cascadeScopes(resolved domain.ResolvedContext, teamOnly bool, explicit []domain.ScopeType) ([]domain.Scope, error) {
	if teamOnly {
		team, err := resolved.Scope(domain.ScopeTeam)
		if err != nil {
			return nil, err
		}
		return []domain.Scope{team}, nil
	}
	if len(explicit) == 0 {
		return resolved.Path(), nil
	}
	scopes := make([]domain.Scope, 0, len(explicit))
	for _, t := range explicit {
		scope, err := resolved.Scope(t)
		if err != nil {
			return nil, err
		}
		scopes = append(scopes, scope)
	}
	return scopes, nil
}
