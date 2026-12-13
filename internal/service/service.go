package service

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/embedder"
	"github.com/vss96/punk-records/internal/store"
)

const (
	similarReportThreshold = 0.90
	dedupThreshold         = 0.92
	defaultMinSimilarity   = 0.20
	defaultSearchLimit     = 10
	maxSearchLimit         = 100
	defaultListLimit       = 50
	maxListLimit           = 200
)

// Service orchestrates org hierarchy resolution, embedding generation, deduplication, and weighted cascade search.
type Service struct {
	store    store.Store
	embedder embedder.Provider
}

// New constructs a Service backed by st and emb.
func New(st store.Store, emb embedder.Provider) *Service {
	return &Service{
		store:    st,
		embedder: emb,
	}
}

// ResolveContext resolves caller org slugs into a ResolvedContext, deriving the
// parent unit from the team when TeamSlug is provided.
func (s *Service) ResolveContext(ctx context.Context, caller domain.CallerContext) (domain.ResolvedContext, error) {
	companySlug := strings.TrimSpace(caller.CompanySlug)
	if companySlug == "" {
		return domain.ResolvedContext{}, fmt.Errorf("company slug is required: %w", domain.ErrInvalidInput)
	}
	co, err := s.store.GetCompanyBySlug(ctx, companySlug)
	if err != nil {
		return domain.ResolvedContext{}, err
	}
	res := domain.ResolvedContext{CompanyID: co.ID, CompanySlug: co.Slug}

	teamSlug := strings.TrimSpace(caller.TeamSlug)
	unitSlug := strings.TrimSpace(caller.UnitSlug)
	funcSlug := strings.TrimSpace(caller.FunctionSlug)

	if teamSlug != "" {
		team, err := s.store.GetTeamBySlug(ctx, co.ID, teamSlug)
		if err != nil {
			return domain.ResolvedContext{}, err
		}
		if unitSlug != "" && team.UnitSlug != unitSlug {
			return domain.ResolvedContext{}, fmt.Errorf("team %q belongs to unit %q, not %q: %w", team.Slug, team.UnitSlug, unitSlug, domain.ErrInvalidInput)
		}
		res.Team = &domain.OrgRef{ID: team.ID, Slug: team.Slug}
		res.Unit = &domain.OrgRef{ID: team.UnitID, Slug: team.UnitSlug}
	} else if unitSlug != "" {
		unit, err := s.store.GetUnitBySlug(ctx, co.ID, unitSlug)
		if err != nil {
			return domain.ResolvedContext{}, err
		}
		res.Unit = &domain.OrgRef{ID: unit.ID, Slug: unit.Slug}
	}

	if funcSlug != "" {
		fn, err := s.store.GetFunctionBySlug(ctx, co.ID, funcSlug)
		if err != nil {
			return domain.ResolvedContext{}, err
		}
		res.Function = &domain.OrgRef{ID: fn.ID, Slug: fn.Slug}
	}
	return res, nil
}

// UpsertCompany creates or updates a company.
func (s *Service) UpsertCompany(ctx context.Context, slug, name string) (*domain.Company, error) {
	slug = strings.TrimSpace(slug)
	name = strings.TrimSpace(name)
	if slug == "" || name == "" {
		return nil, fmt.Errorf("company slug and name are required: %w", domain.ErrInvalidInput)
	}
	return s.store.UpsertCompany(ctx, slug, name)
}

// ListCompanies lists all companies.
func (s *Service) ListCompanies(ctx context.Context) ([]domain.Company, error) {
	return s.store.ListCompanies(ctx)
}

// UpsertUnit creates or updates a unit within a company.
func (s *Service) UpsertUnit(ctx context.Context, companySlug, slug, name string) (*domain.Unit, error) {
	slug = strings.TrimSpace(slug)
	name = strings.TrimSpace(name)
	if strings.TrimSpace(companySlug) == "" || slug == "" || name == "" {
		return nil, fmt.Errorf("company, unit slug, and name are required: %w", domain.ErrInvalidInput)
	}
	co, err := s.store.GetCompanyBySlug(ctx, companySlug)
	if err != nil {
		return nil, err
	}
	return s.store.UpsertUnit(ctx, co.ID, slug, name)
}

// ListUnits lists units in a company.
func (s *Service) ListUnits(ctx context.Context, companySlug string) ([]domain.Unit, error) {
	co, err := s.store.GetCompanyBySlug(ctx, strings.TrimSpace(companySlug))
	if err != nil {
		return nil, err
	}
	return s.store.ListUnits(ctx, co.ID)
}

// UpsertTeam creates or updates a team under a unit in a company.
func (s *Service) UpsertTeam(ctx context.Context, companySlug, unitSlug, slug, name string) (*domain.Team, error) {
	slug = strings.TrimSpace(slug)
	name = strings.TrimSpace(name)
	if strings.TrimSpace(companySlug) == "" || strings.TrimSpace(unitSlug) == "" || slug == "" || name == "" {
		return nil, fmt.Errorf("company, unit, team slug, and name are required: %w", domain.ErrInvalidInput)
	}
	co, err := s.store.GetCompanyBySlug(ctx, companySlug)
	if err != nil {
		return nil, err
	}
	unit, err := s.store.GetUnitBySlug(ctx, co.ID, unitSlug)
	if err != nil {
		return nil, err
	}
	return s.store.UpsertTeam(ctx, co.ID, unit.ID, slug, name)
}

// ListTeams lists teams in a company.
func (s *Service) ListTeams(ctx context.Context, companySlug string) ([]domain.Team, error) {
	co, err := s.store.GetCompanyBySlug(ctx, strings.TrimSpace(companySlug))
	if err != nil {
		return nil, err
	}
	return s.store.ListTeams(ctx, co.ID)
}

// UpsertFunction creates or updates a cross-cutting function in a company.
func (s *Service) UpsertFunction(ctx context.Context, companySlug, slug, name string) (*domain.Function, error) {
	slug = strings.TrimSpace(slug)
	name = strings.TrimSpace(name)
	if strings.TrimSpace(companySlug) == "" || slug == "" || name == "" {
		return nil, fmt.Errorf("company, function slug, and name are required: %w", domain.ErrInvalidInput)
	}
	co, err := s.store.GetCompanyBySlug(ctx, companySlug)
	if err != nil {
		return nil, err
	}
	return s.store.UpsertFunction(ctx, co.ID, slug, name)
}

// ListFunctions lists functions in a company.
func (s *Service) ListFunctions(ctx context.Context, companySlug string) ([]domain.Function, error) {
	co, err := s.store.GetCompanyBySlug(ctx, strings.TrimSpace(companySlug))
	if err != nil {
		return nil, err
	}
	return s.store.ListFunctions(ctx, co.ID)
}

// GetOrgHierarchy returns the complete matrix org hierarchy for a company.
func (s *Service) GetOrgHierarchy(ctx context.Context, companySlug string) (*domain.OrgHierarchy, error) {
	co, err := s.store.GetCompanyBySlug(ctx, strings.TrimSpace(companySlug))
	if err != nil {
		return nil, err
	}
	return s.store.GetOrgHierarchy(ctx, co.ID)
}

// StoreFact embeds and stores a fact in the caller's chosen org scope, handling near-duplicate detection and superseding.
func (s *Service) StoreFact(ctx context.Context, input domain.StoreFactInput) (*domain.StoreFactResult, error) {
	req, err := parseStoreFact(input, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	resolved, err := s.ResolveContext(ctx, input.Context)
	if err != nil {
		return nil, err
	}
	scope, err := targetScope(resolved, req.scopeType)
	if err != nil {
		return nil, err
	}
	// Superseding retires the old fact, so it must be on the caller's path,
	// like an archive. (A dedup supersede picks a fact in scope, which is.)
	if input.SupersedesFactID != nil {
		if _, err := s.factOnPath(ctx, resolved, *input.SupersedesFactID); err != nil {
			return nil, err
		}
	}

	emb, err := embedder.Embed(ctx, s.embedder, req.textToEmbed(), embedder.TaskDocument)
	if err != nil {
		return nil, err
	}

	similar, err := s.store.FindSimilarInScope(ctx, store.SimilarScopeQuery{
		CompanyID:     resolved.CompanyID,
		Scope:         scope,
		Query:         emb,
		MinSimilarity: similarReportThreshold,
		Limit:         5,
	})
	if err != nil {
		return nil, err
	}

	supersedeID := input.SupersedesFactID
	if supersedeID == nil && len(similar) > 0 && similar[0].Similarity >= dedupThreshold {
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
		}
	}

	inserted, err := s.store.InsertFact(ctx, domain.NewFact{
		CompanyID:       resolved.CompanyID,
		Scope:           scope,
		Content:         req.content,
		Summary:         req.summary,
		Tags:            req.tags,
		Metadata:        input.Metadata,
		SourceSessionID: strings.TrimSpace(input.Context.SessionID),
		SourceAgent:     strings.TrimSpace(input.Context.Agent),
		CreatedBy:       strings.TrimSpace(input.Context.User),
		Confidence:      req.confidence,
		ExpiresAt:       req.expiresAt,
		Embedding:       emb,
	}, supersedeID)
	if err != nil {
		return nil, err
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
	resolved, err := s.ResolveContext(ctx, input.Context)
	if err != nil {
		return nil, err
	}
	scopes, err := cascadeScopes(resolved, input.TeamOnly, req.scopeTypes)
	if err != nil {
		return nil, err
	}

	q, err := embedder.Embed(ctx, s.embedder, req.query, embedder.TaskQuery)
	if err != nil {
		return nil, err
	}
	return s.store.SearchCascade(ctx, store.CascadeSearchQuery{
		CompanyID:     resolved.CompanyID,
		Scopes:        scopes,
		Query:         q,
		Tags:          req.tags,
		MinSimilarity: req.minSimilarity,
		PerScopeLimit: req.limit * 2,
		Limit:         req.limit,
		Weights:       req.weights,
	})
}

// factOnPath fetches fact id if it is on the caller's path: in the caller's
// company and in one of the scopes of resolved.Path(). Any other fact is
// ErrNotFound, exactly like a missing one (ADR-0011).
func (s *Service) factOnPath(ctx context.Context, resolved domain.ResolvedContext, id uuid.UUID) (*domain.Fact, error) {
	f, err := s.store.GetFact(ctx, resolved.CompanyID, id)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(resolved.Path(), f.Scope) {
		return nil, fmt.Errorf("fact %s: %w", id, domain.ErrNotFound)
	}
	return f, nil
}

// GetFact fetches a single fact on the caller's path by UUID. Any other fact,
// in another company or in an off-path scope, is reported as ErrNotFound.
func (s *Service) GetFact(ctx context.Context, caller domain.CallerContext, id uuid.UUID) (*domain.Fact, error) {
	resolved, err := s.ResolveContext(ctx, caller)
	if err != nil {
		return nil, err
	}
	return s.factOnPath(ctx, resolved, id)
}

// ArchiveFact marks a fact on the caller's path as archived so it no longer
// appears in searches. Any other fact is reported as ErrNotFound.
func (s *Service) ArchiveFact(ctx context.Context, caller domain.CallerContext, id uuid.UUID) error {
	resolved, err := s.ResolveContext(ctx, caller)
	if err != nil {
		return err
	}
	// Checking before archiving is race-free: a fact's company and scope never change.
	if _, err := s.factOnPath(ctx, resolved, id); err != nil {
		return err
	}
	return s.store.ArchiveFact(ctx, resolved.CompanyID, id)
}

// ListFacts lists active facts for a resolved caller context and optional scope filter.
func (s *Service) ListFacts(ctx context.Context, input domain.ListFactsInput) ([]domain.Fact, error) {
	var scopeType domain.ScopeType
	if strings.TrimSpace(string(input.ScopeType)) != "" {
		t, err := domain.ParseScopeType(string(input.ScopeType))
		if err != nil {
			return nil, err
		}
		scopeType = t
	}
	resolved, err := s.ResolveContext(ctx, input.Context)
	if err != nil {
		return nil, err
	}
	scope, err := targetScope(resolved, scopeType)
	if err != nil {
		return nil, err
	}
	return s.store.ListFacts(ctx, store.ListFilter{
		CompanyID: resolved.CompanyID,
		Scope:     scope,
		Tag:       strings.TrimSpace(input.Tag),
		Status:    domain.StatusActive,
		Limit:     clamp(input.Limit, defaultListLimit, maxListLimit),
		Offset:    max(input.Offset, 0),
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
