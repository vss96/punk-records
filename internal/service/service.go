package service

import (
	"context"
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
	dedupThreshold         = 0.92
	defaultMinSimilarity   = 0.20
	defaultSearchLimit     = 10
	maxSearchLimit         = 100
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

// ResolveContext resolves caller org slugs into validated IDs, deriving parent Unit from Team when TeamSlug is provided.
func (s *Service) ResolveContext(ctx context.Context, caller domain.CallerContext) (domain.ResolvedContext, error) {
	companySlug := strings.TrimSpace(caller.CompanySlug)
	if companySlug == "" {
		return domain.ResolvedContext{}, fmt.Errorf("company slug is required: %w", domain.ErrInvalidInput)
	}
	co, err := s.store.GetCompanyBySlug(ctx, companySlug)
	if err != nil {
		return domain.ResolvedContext{}, err
	}

	res := domain.ResolvedContext{
		CompanyID:   co.ID,
		CompanySlug: co.Slug,
	}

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
		teamID := team.ID
		unitID := team.UnitID
		res.TeamID = &teamID
		res.TeamSlug = team.Slug
		res.UnitID = &unitID
		res.UnitSlug = team.UnitSlug
	} else if unitSlug != "" {
		unit, err := s.store.GetUnitBySlug(ctx, co.ID, unitSlug)
		if err != nil {
			return domain.ResolvedContext{}, err
		}
		unitID := unit.ID
		res.UnitID = &unitID
		res.UnitSlug = unit.Slug
	}

	if funcSlug != "" {
		fn, err := s.store.GetFunctionBySlug(ctx, co.ID, funcSlug)
		if err != nil {
			return domain.ResolvedContext{}, err
		}
		fnID := fn.ID
		res.FunctionID = &fnID
		res.FunctionSlug = fn.Slug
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
	content := strings.TrimSpace(input.Content)
	if content == "" {
		return nil, fmt.Errorf("fact content is required: %w", domain.ErrInvalidInput)
	}
	summary := strings.TrimSpace(input.Summary)

	resolved, err := s.ResolveContext(ctx, input.Context)
	if err != nil {
		return nil, err
	}

	scope := input.ScopeType
	if scope == "" {
		if resolved.TeamID != nil {
			scope = domain.ScopeTeam
		} else {
			return nil, fmt.Errorf("scope_type is required when no team is in context: %w", domain.ErrInvalidInput)
		}
	}
	if !scope.Valid() {
		return nil, fmt.Errorf("invalid scope_type %q: %w", scope, domain.ErrInvalidInput)
	}

	dedupMode := input.DedupMode
	if dedupMode == "" {
		dedupMode = domain.DedupAllow
	}
	if !dedupMode.Valid() {
		return nil, fmt.Errorf("invalid dedup_mode %q: %w", dedupMode, domain.ErrInvalidInput)
	}

	confidence := input.Confidence
	if confidence == 0 {
		confidence = 1.0
	}
	if confidence <= 0 || confidence > 1.0 {
		return nil, fmt.Errorf("confidence must be in (0, 1]: %w", domain.ErrInvalidInput)
	}

	var teamID, unitID, funcID *uuid.UUID
	switch scope {
	case domain.ScopeTeam:
		if resolved.TeamID == nil {
			return nil, fmt.Errorf("team is required in context to store a team fact: %w", domain.ErrInvalidInput)
		}
		teamID = resolved.TeamID
	case domain.ScopeUnit:
		if resolved.UnitID == nil {
			return nil, fmt.Errorf("unit (or team belonging to a unit) is required in context to store a unit fact: %w", domain.ErrInvalidInput)
		}
		unitID = resolved.UnitID
	case domain.ScopeFunction:
		if resolved.FunctionID == nil {
			return nil, fmt.Errorf("function is required in context to store a function fact: %w", domain.ErrInvalidInput)
		}
		funcID = resolved.FunctionID
	case domain.ScopeCompany:
		// No sub-entity ID required.
	}

	var expiresAt *time.Time
	if input.TTLHours != nil {
		if *input.TTLHours <= 0 {
			return nil, fmt.Errorf("ttl_hours must be positive: %w", domain.ErrInvalidInput)
		}
		exp := time.Now().UTC().Add(time.Duration(*input.TTLHours) * time.Hour)
		expiresAt = &exp
	}

	textToEmbed := content
	if summary != "" {
		textToEmbed = summary + "\n" + content
	}
	vec, err := s.embedder.Embed(ctx, textToEmbed, embedder.TaskDocument)
	if err != nil {
		return nil, fmt.Errorf("generate embedding: %w", err)
	}
	if err := embedder.ValidateVector(vec, s.embedder.Dimensions()); err != nil {
		return nil, fmt.Errorf("validate embedding: %w", err)
	}

	similar, err := s.store.FindSimilarInScope(ctx, store.SimilarScopeQuery{
		CompanyID:      resolved.CompanyID,
		ScopeType:      scope,
		TeamID:         teamID,
		UnitID:         unitID,
		FunctionID:     funcID,
		QueryEmbedding: vec,
		EmbeddingModel: s.embedder.Model(),
		EmbeddingDim:   len(vec),
		MinSimilarity:  similarReportThreshold,
		Limit:          5,
	})
	if err != nil {
		return nil, err
	}

	supersedeID := input.SupersedesFactID
	if supersedeID == nil && len(similar) > 0 && similar[0].Similarity >= dedupThreshold {
		switch dedupMode {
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

	fact := &domain.Fact{
		CompanyID:       resolved.CompanyID,
		ScopeType:       scope,
		TeamID:          teamID,
		UnitID:          unitID,
		FunctionID:      funcID,
		Content:         content,
		Summary:         summary,
		Tags:            normalizeTags(input.Tags),
		Metadata:        input.Metadata,
		SourceSessionID: strings.TrimSpace(input.Context.SessionID),
		SourceAgent:     strings.TrimSpace(input.Context.Agent),
		CreatedBy:       strings.TrimSpace(input.Context.User),
		Confidence:      confidence,
		Status:          domain.StatusActive,
		ExpiresAt:       expiresAt,
		Embedding:       vec,
		EmbeddingModel:  s.embedder.Model(),
		EmbeddingDim:    len(vec),
	}

	inserted, err := s.store.InsertFact(ctx, fact, supersedeID)
	if err != nil {
		return nil, err
	}
	return &domain.StoreFactResult{
		Fact:            *inserted,
		Deduplicated:    false,
		SupersededID:    supersedeID,
		SimilarExisting: similar,
	}, nil
}

// SearchFacts executes a weighted upward cascade semantic search across the caller's matrix org path.
func (s *Service) SearchFacts(ctx context.Context, input domain.SearchFactsInput) ([]domain.ScoredFact, error) {
	query := strings.TrimSpace(input.Query)
	if query == "" {
		return nil, fmt.Errorf("search query is required: %w", domain.ErrInvalidInput)
	}

	resolved, err := s.ResolveContext(ctx, input.Context)
	if err != nil {
		return nil, err
	}

	targets, err := buildCascadeTargets(resolved, input.TeamOnly, input.Scopes)
	if err != nil {
		return nil, err
	}

	limit := input.Limit
	if limit <= 0 {
		limit = defaultSearchLimit
	}
	if limit > maxSearchLimit {
		limit = maxSearchLimit
	}

	minSim := defaultMinSimilarity
	if input.MinSimilarity != nil {
		minSim = *input.MinSimilarity
	}

	weights := domain.DefaultScopeWeights()
	if input.Weights != nil {
		weights = *input.Weights
	}

	qVec, err := s.embedder.Embed(ctx, query, embedder.TaskQuery)
	if err != nil {
		return nil, fmt.Errorf("generate query embedding: %w", err)
	}
	if err := embedder.ValidateVector(qVec, s.embedder.Dimensions()); err != nil {
		return nil, fmt.Errorf("validate query embedding: %w", err)
	}

	return s.store.SearchCascade(ctx, store.CascadeSearchQuery{
		CompanyID:      resolved.CompanyID,
		Targets:        targets,
		QueryEmbedding: qVec,
		EmbeddingModel: s.embedder.Model(),
		EmbeddingDim:   len(qVec),
		Tags:           normalizeTags(input.Tags),
		MinSimilarity:  minSim,
		PerScopeLimit:  limit * 2,
		Limit:          limit,
		Weights:        weights,
	})
}

// GetFact fetches a single fact by UUID.
func (s *Service) GetFact(ctx context.Context, id uuid.UUID) (*domain.Fact, error) {
	return s.store.GetFact(ctx, id)
}

// ArchiveFact marks a fact as archived so it no longer appears in searches.
func (s *Service) ArchiveFact(ctx context.Context, id uuid.UUID) error {
	return s.store.ArchiveFact(ctx, id)
}

// ListFacts lists active facts for a resolved caller context and optional scope filter.
func (s *Service) ListFacts(ctx context.Context, input domain.ListFactsInput) ([]domain.Fact, error) {
	resolved, err := s.ResolveContext(ctx, input.Context)
	if err != nil {
		return nil, err
	}

	scope := input.ScopeType
	if scope != "" && !scope.Valid() {
		return nil, fmt.Errorf("invalid scope_type %q: %w", scope, domain.ErrInvalidInput)
	}
	if scope == domain.ScopeTeam && resolved.TeamID == nil {
		return nil, fmt.Errorf("team is required in context to list team facts: %w", domain.ErrInvalidInput)
	}
	if scope == domain.ScopeUnit && resolved.UnitID == nil {
		return nil, fmt.Errorf("unit is required in context to list unit facts: %w", domain.ErrInvalidInput)
	}
	if scope == domain.ScopeFunction && resolved.FunctionID == nil {
		return nil, fmt.Errorf("function is required in context to list function facts: %w", domain.ErrInvalidInput)
	}

	limit := input.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}

	return s.store.ListFacts(ctx, store.ListFilter{
		CompanyID:  resolved.CompanyID,
		ScopeType:  scope,
		TeamID:     resolved.TeamID,
		UnitID:     resolved.UnitID,
		FunctionID: resolved.FunctionID,
		Tag:        strings.TrimSpace(input.Tag),
		Status:     domain.StatusActive,
		Limit:      limit,
		Offset:     input.Offset,
	})
}

func buildCascadeTargets(resolved domain.ResolvedContext, teamOnly bool, explicit []domain.ScopeType) ([]store.ScopeTarget, error) {
	if teamOnly {
		if resolved.TeamID == nil {
			return nil, fmt.Errorf("team is required in context when team_only=true: %w", domain.ErrInvalidInput)
		}
		return []store.ScopeTarget{{ScopeType: domain.ScopeTeam, TeamID: resolved.TeamID}}, nil
	}

	var scopes []domain.ScopeType
	if len(explicit) > 0 {
		seen := make(map[domain.ScopeType]bool, len(explicit))
		for _, sc := range explicit {
			if !sc.Valid() {
				return nil, fmt.Errorf("invalid scope %q: %w", sc, domain.ErrInvalidInput)
			}
			if seen[sc] {
				continue
			}
			seen[sc] = true
			scopes = append(scopes, sc)
		}
	} else {
		if resolved.TeamID != nil {
			scopes = append(scopes, domain.ScopeTeam)
		}
		if resolved.UnitID != nil {
			scopes = append(scopes, domain.ScopeUnit)
		}
		if resolved.FunctionID != nil {
			scopes = append(scopes, domain.ScopeFunction)
		}
		scopes = append(scopes, domain.ScopeCompany)
	}

	targets := make([]store.ScopeTarget, 0, len(scopes))
	for _, sc := range scopes {
		switch sc {
		case domain.ScopeTeam:
			if resolved.TeamID == nil {
				return nil, fmt.Errorf("team scope requested, but no team in context: %w", domain.ErrInvalidInput)
			}
			targets = append(targets, store.ScopeTarget{ScopeType: domain.ScopeTeam, TeamID: resolved.TeamID})
		case domain.ScopeUnit:
			if resolved.UnitID == nil {
				return nil, fmt.Errorf("unit scope requested, but no unit in context: %w", domain.ErrInvalidInput)
			}
			targets = append(targets, store.ScopeTarget{ScopeType: domain.ScopeUnit, UnitID: resolved.UnitID})
		case domain.ScopeFunction:
			if resolved.FunctionID == nil {
				return nil, fmt.Errorf("function scope requested, but no function in context: %w", domain.ErrInvalidInput)
			}
			targets = append(targets, store.ScopeTarget{ScopeType: domain.ScopeFunction, FunctionID: resolved.FunctionID})
		case domain.ScopeCompany:
			targets = append(targets, store.ScopeTarget{ScopeType: domain.ScopeCompany})
		}
	}
	return targets, nil
}

func normalizeTags(tags []string) []string {
	if len(tags) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(tags))
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		trimmed := strings.TrimSpace(t)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}
