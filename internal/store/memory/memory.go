package memory

import (
	"context"
	"fmt"
	"math"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/store"
)

// Store is an in-memory, thread-safe implementation of store.Store for testing and local dev.
type Store struct {
	mu        sync.RWMutex
	companies map[uuid.UUID]domain.Company
	units     map[uuid.UUID]domain.Unit
	teams     map[uuid.UUID]domain.Team
	functions map[uuid.UUID]domain.Function
	facts     map[uuid.UUID]domain.Fact
}

// New constructs an empty in-memory Store.
func New() *Store {
	return &Store{
		companies: make(map[uuid.UUID]domain.Company),
		units:     make(map[uuid.UUID]domain.Unit),
		teams:     make(map[uuid.UUID]domain.Team),
		functions: make(map[uuid.UUID]domain.Function),
		facts:     make(map[uuid.UUID]domain.Fact),
	}
}

func (s *Store) UpsertCompany(_ context.Context, slug, name string) (*domain.Company, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, c := range s.companies {
		if c.Slug == slug {
			c.Name = name
			s.companies[id] = c
			copyC := c
			return &copyC, nil
		}
	}
	c := domain.Company{
		ID:        uuid.New(),
		Slug:      slug,
		Name:      name,
		CreatedAt: time.Now().UTC(),
	}
	s.companies[c.ID] = c
	copyC := c
	return &copyC, nil
}

func (s *Store) GetCompanyBySlug(_ context.Context, slug string) (*domain.Company, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, c := range s.companies {
		if c.Slug == slug {
			copyC := c
			return &copyC, nil
		}
	}
	return nil, fmt.Errorf("company %q: %w", slug, domain.ErrNotFound)
}

func (s *Store) ListCompanies(_ context.Context) ([]domain.Company, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]domain.Company, 0, len(s.companies))
	for _, c := range s.companies {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out, nil
}

func (s *Store) UpsertUnit(_ context.Context, companyID uuid.UUID, slug, name string) (*domain.Unit, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.companies[companyID]; !ok {
		return nil, fmt.Errorf("company %s: %w", companyID, domain.ErrNotFound)
	}
	for id, u := range s.units {
		if u.CompanyID == companyID && u.Slug == slug {
			u.Name = name
			s.units[id] = u
			copyU := u
			return &copyU, nil
		}
	}
	u := domain.Unit{
		ID:        uuid.New(),
		CompanyID: companyID,
		Slug:      slug,
		Name:      name,
		CreatedAt: time.Now().UTC(),
	}
	s.units[u.ID] = u
	copyU := u
	return &copyU, nil
}

func (s *Store) GetUnitBySlug(_ context.Context, companyID uuid.UUID, slug string) (*domain.Unit, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, u := range s.units {
		if u.CompanyID == companyID && u.Slug == slug {
			copyU := u
			return &copyU, nil
		}
	}
	return nil, fmt.Errorf("unit %q: %w", slug, domain.ErrNotFound)
}

func (s *Store) ListUnits(_ context.Context, companyID uuid.UUID) ([]domain.Unit, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []domain.Unit
	for _, u := range s.units {
		if u.CompanyID == companyID {
			out = append(out, u)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out, nil
}

func (s *Store) UpsertTeam(_ context.Context, companyID, unitID uuid.UUID, slug, name string) (*domain.Team, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.units[unitID]
	if !ok || u.CompanyID != companyID {
		return nil, fmt.Errorf("unit %s in company %s: %w", unitID, companyID, domain.ErrNotFound)
	}
	for id, t := range s.teams {
		if t.CompanyID == companyID && t.Slug == slug {
			t.UnitID = unitID
			t.UnitSlug = u.Slug
			t.Name = name
			s.teams[id] = t
			copyT := t
			return &copyT, nil
		}
	}
	t := domain.Team{
		ID:        uuid.New(),
		CompanyID: companyID,
		UnitID:    unitID,
		UnitSlug:  u.Slug,
		Slug:      slug,
		Name:      name,
		CreatedAt: time.Now().UTC(),
	}
	s.teams[t.ID] = t
	copyT := t
	return &copyT, nil
}

func (s *Store) GetTeamBySlug(_ context.Context, companyID uuid.UUID, slug string) (*domain.Team, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, t := range s.teams {
		if t.CompanyID == companyID && t.Slug == slug {
			copyT := t
			if u, ok := s.units[t.UnitID]; ok {
				copyT.UnitSlug = u.Slug
			}
			return &copyT, nil
		}
	}
	return nil, fmt.Errorf("team %q: %w", slug, domain.ErrNotFound)
}

func (s *Store) ListTeams(_ context.Context, companyID uuid.UUID) ([]domain.Team, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []domain.Team
	for _, t := range s.teams {
		if t.CompanyID == companyID {
			copyT := t
			if u, ok := s.units[t.UnitID]; ok {
				copyT.UnitSlug = u.Slug
			}
			out = append(out, copyT)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out, nil
}

func (s *Store) UpsertFunction(_ context.Context, companyID uuid.UUID, slug, name string) (*domain.Function, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.companies[companyID]; !ok {
		return nil, fmt.Errorf("company %s: %w", companyID, domain.ErrNotFound)
	}
	for id, fn := range s.functions {
		if fn.CompanyID == companyID && fn.Slug == slug {
			fn.Name = name
			s.functions[id] = fn
			copyF := fn
			return &copyF, nil
		}
	}
	fn := domain.Function{
		ID:        uuid.New(),
		CompanyID: companyID,
		Slug:      slug,
		Name:      name,
		CreatedAt: time.Now().UTC(),
	}
	s.functions[fn.ID] = fn
	copyF := fn
	return &copyF, nil
}

func (s *Store) GetFunctionBySlug(_ context.Context, companyID uuid.UUID, slug string) (*domain.Function, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, fn := range s.functions {
		if fn.CompanyID == companyID && fn.Slug == slug {
			copyF := fn
			return &copyF, nil
		}
	}
	return nil, fmt.Errorf("function %q: %w", slug, domain.ErrNotFound)
}

func (s *Store) ListFunctions(_ context.Context, companyID uuid.UUID) ([]domain.Function, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []domain.Function
	for _, fn := range s.functions {
		if fn.CompanyID == companyID {
			out = append(out, fn)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out, nil
}

func (s *Store) GetOrgHierarchy(ctx context.Context, companyID uuid.UUID) (*domain.OrgHierarchy, error) {
	s.mu.RLock()
	c, ok := s.companies[companyID]
	s.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("company %s: %w", companyID, domain.ErrNotFound)
	}
	units, _ := s.ListUnits(ctx, companyID)
	teams, _ := s.ListTeams(ctx, companyID)
	funcs, _ := s.ListFunctions(ctx, companyID)
	return &domain.OrgHierarchy{
		Company:   c,
		Units:     units,
		Teams:     teams,
		Functions: funcs,
	}, nil
}

func (s *Store) InsertFact(_ context.Context, fact *domain.Fact, supersedeID *uuid.UUID) (*domain.Fact, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.validateFactRefsLocked(fact); err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	stored := cloneFact(*fact)
	if stored.ID == uuid.Nil {
		stored.ID = uuid.New()
	}
	if stored.Status == "" {
		stored.Status = domain.StatusActive
	}
	if stored.Confidence == 0 {
		stored.Confidence = 1.0
	}
	stored.CreatedAt = now
	stored.UpdatedAt = now
	stored.ScopeSlug = s.scopeSlugLocked(stored)

	if supersedeID != nil {
		oldFact, ok := s.facts[*supersedeID]
		if !ok || oldFact.CompanyID != stored.CompanyID {
			return nil, fmt.Errorf("supersedes_fact_id %s: %w", *supersedeID, domain.ErrNotFound)
		}
		oldFact.Status = domain.StatusSuperseded
		newID := stored.ID
		oldFact.SupersededBy = &newID
		oldFact.UpdatedAt = now
		s.facts[oldFact.ID] = oldFact
	}

	s.facts[stored.ID] = stored
	out := cloneFact(stored)
	return &out, nil
}

func (s *Store) GetFact(_ context.Context, id uuid.UUID) (*domain.Fact, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	f, ok := s.facts[id]
	if !ok {
		return nil, fmt.Errorf("fact %s: %w", id, domain.ErrNotFound)
	}
	out := cloneFact(f)
	out.ScopeSlug = s.scopeSlugLocked(out)
	return &out, nil
}

func (s *Store) ArchiveFact(_ context.Context, id uuid.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.facts[id]
	if !ok {
		return fmt.Errorf("fact %s: %w", id, domain.ErrNotFound)
	}
	f.Status = domain.StatusArchived
	f.UpdatedAt = time.Now().UTC()
	s.facts[id] = f
	return nil
}

func (s *Store) ListFacts(_ context.Context, filter store.ListFilter) ([]domain.Fact, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	now := time.Now().UTC()
	status := filter.Status
	if status == "" {
		status = domain.StatusActive
	}

	var matched []domain.Fact
	for _, f := range s.facts {
		if f.CompanyID != filter.CompanyID || f.Status != status {
			continue
		}
		if f.ExpiresAt != nil && !f.ExpiresAt.After(now) {
			continue
		}
		if filter.ScopeType != "" && f.ScopeType != filter.ScopeType {
			continue
		}
		if !matchesScopeIDs(f, filter.ScopeType, filter.TeamID, filter.UnitID, filter.FunctionID) {
			continue
		}
		if filter.Tag != "" && !hasAllTags(f.Tags, []string{filter.Tag}) {
			continue
		}
		cf := cloneFact(f)
		cf.ScopeSlug = s.scopeSlugLocked(cf)
		matched = append(matched, cf)
	}

	sort.Slice(matched, func(i, j int) bool {
		return matched[i].CreatedAt.After(matched[j].CreatedAt)
	})

	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}
	if offset >= len(matched) {
		return []domain.Fact{}, nil
	}
	matched = matched[offset:]
	limit := filter.Limit
	if limit > 0 && len(matched) > limit {
		matched = matched[:limit]
	}
	return matched, nil
}

func (s *Store) FindSimilarInScope(_ context.Context, params store.SimilarScopeQuery) ([]domain.ScoredFact, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	now := time.Now().UTC()

	var results []domain.ScoredFact
	for _, f := range s.facts {
		if f.CompanyID != params.CompanyID || f.Status != domain.StatusActive {
			continue
		}
		if f.ExpiresAt != nil && !f.ExpiresAt.After(now) {
			continue
		}
		if f.EmbeddingModel != params.EmbeddingModel || f.EmbeddingDim != params.EmbeddingDim {
			continue
		}
		if f.ScopeType != params.ScopeType || !matchesScopeIDs(f, params.ScopeType, params.TeamID, params.UnitID, params.FunctionID) {
			continue
		}
		sim := cosineSimilarity(f.Embedding, params.QueryEmbedding)
		if sim >= params.MinSimilarity {
			cf := cloneFact(f)
			cf.ScopeSlug = s.scopeSlugLocked(cf)
			results = append(results, domain.ScoredFact{
				Fact:        cf,
				Similarity:  sim,
				ScopeWeight: 1.0,
				FinalScore:  sim,
			})
		}
	}

	sort.Slice(results, func(i, j int) bool {
		return results[i].Similarity > results[j].Similarity
	})
	if params.Limit > 0 && len(results) > params.Limit {
		results = results[:params.Limit]
	}
	return results, nil
}

func (s *Store) SearchCascade(_ context.Context, params store.CascadeSearchQuery) ([]domain.ScoredFact, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	now := time.Now().UTC()

	perScopeLimit := params.PerScopeLimit
	if perScopeLimit <= 0 {
		perScopeLimit = params.Limit * 2
	}
	if perScopeLimit <= 0 {
		perScopeLimit = 20
	}

	var combined []domain.ScoredFact
	for _, target := range params.Targets {
		var branch []domain.ScoredFact
		weight := params.Weights.WeightFor(target.ScopeType)
		for _, f := range s.facts {
			if f.CompanyID != params.CompanyID || f.Status != domain.StatusActive {
				continue
			}
			if f.ExpiresAt != nil && !f.ExpiresAt.After(now) {
				continue
			}
			if f.EmbeddingModel != params.EmbeddingModel || f.EmbeddingDim != params.EmbeddingDim {
				continue
			}
			if f.ScopeType != target.ScopeType || !matchesScopeIDs(f, target.ScopeType, target.TeamID, target.UnitID, target.FunctionID) {
				continue
			}
			if len(params.Tags) > 0 && !hasAllTags(f.Tags, params.Tags) {
				continue
			}
			sim := cosineSimilarity(f.Embedding, params.QueryEmbedding)
			if sim < params.MinSimilarity {
				continue
			}
			cf := cloneFact(f)
			cf.ScopeSlug = s.scopeSlugLocked(cf)
			branch = append(branch, domain.ScoredFact{
				Fact:        cf,
				Similarity:  sim,
				ScopeWeight: weight,
				FinalScore:  sim * weight,
			})
		}
		sort.Slice(branch, func(i, j int) bool {
			return branch[i].Similarity > branch[j].Similarity
		})
		if len(branch) > perScopeLimit {
			branch = branch[:perScopeLimit]
		}
		combined = append(combined, branch...)
	}

	sort.Slice(combined, func(i, j int) bool {
		if combined[i].FinalScore != combined[j].FinalScore {
			return combined[i].FinalScore > combined[j].FinalScore
		}
		return combined[i].Fact.CreatedAt.After(combined[j].Fact.CreatedAt)
	})
	if params.Limit > 0 && len(combined) > params.Limit {
		combined = combined[:params.Limit]
	}
	return combined, nil
}

func (s *Store) validateFactRefsLocked(f *domain.Fact) error {
	if _, ok := s.companies[f.CompanyID]; !ok {
		return fmt.Errorf("company %s: %w", f.CompanyID, domain.ErrNotFound)
	}
	switch f.ScopeType {
	case domain.ScopeTeam:
		if f.TeamID == nil || f.UnitID != nil || f.FunctionID != nil {
			return fmt.Errorf("team scope requires only team_id: %w", domain.ErrInvalidInput)
		}
		t, ok := s.teams[*f.TeamID]
		if !ok || t.CompanyID != f.CompanyID {
			return fmt.Errorf("team %s: %w", *f.TeamID, domain.ErrNotFound)
		}
	case domain.ScopeUnit:
		if f.UnitID == nil || f.TeamID != nil || f.FunctionID != nil {
			return fmt.Errorf("unit scope requires only unit_id: %w", domain.ErrInvalidInput)
		}
		u, ok := s.units[*f.UnitID]
		if !ok || u.CompanyID != f.CompanyID {
			return fmt.Errorf("unit %s: %w", *f.UnitID, domain.ErrNotFound)
		}
	case domain.ScopeFunction:
		if f.FunctionID == nil || f.TeamID != nil || f.UnitID != nil {
			return fmt.Errorf("function scope requires only function_id: %w", domain.ErrInvalidInput)
		}
		fn, ok := s.functions[*f.FunctionID]
		if !ok || fn.CompanyID != f.CompanyID {
			return fmt.Errorf("function %s: %w", *f.FunctionID, domain.ErrNotFound)
		}
	case domain.ScopeCompany:
		if f.TeamID != nil || f.UnitID != nil || f.FunctionID != nil {
			return fmt.Errorf("company scope must not set team_id, unit_id, or function_id: %w", domain.ErrInvalidInput)
		}
	default:
		return fmt.Errorf("unknown scope_type %q: %w", f.ScopeType, domain.ErrInvalidInput)
	}
	return nil
}

func (s *Store) scopeSlugLocked(f domain.Fact) string {
	switch f.ScopeType {
	case domain.ScopeTeam:
		if f.TeamID != nil {
			if t, ok := s.teams[*f.TeamID]; ok {
				return t.Slug
			}
		}
	case domain.ScopeUnit:
		if f.UnitID != nil {
			if u, ok := s.units[*f.UnitID]; ok {
				return u.Slug
			}
		}
	case domain.ScopeFunction:
		if f.FunctionID != nil {
			if fn, ok := s.functions[*f.FunctionID]; ok {
				return fn.Slug
			}
		}
	case domain.ScopeCompany:
		if c, ok := s.companies[f.CompanyID]; ok {
			return c.Slug
		}
	}
	return ""
}

func matchesScopeIDs(f domain.Fact, scope domain.ScopeType, teamID, unitID, funcID *uuid.UUID) bool {
	switch scope {
	case domain.ScopeTeam:
		return teamID != nil && f.TeamID != nil && *f.TeamID == *teamID
	case domain.ScopeUnit:
		return unitID != nil && f.UnitID != nil && *f.UnitID == *unitID
	case domain.ScopeFunction:
		return funcID != nil && f.FunctionID != nil && *f.FunctionID == *funcID
	case domain.ScopeCompany:
		return true
	case "":
		return true
	default:
		return false
	}
}

func hasAllTags(factTags, required []string) bool {
	if len(required) == 0 {
		return true
	}
	set := make(map[string]struct{}, len(factTags))
	for _, t := range factTags {
		set[t] = struct{}{}
	}
	for _, req := range required {
		if _, ok := set[req]; !ok {
			return false
		}
	}
	return true
}

func cosineSimilarity(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, normA, normB float64
	for i := range a {
		fa := float64(a[i])
		fb := float64(b[i])
		dot += fa * fb
		normA += fa * fa
		normB += fb * fb
	}
	denom := math.Sqrt(normA) * math.Sqrt(normB)
	if denom == 0 {
		return 0
	}
	return dot / denom
}

func cloneFact(f domain.Fact) domain.Fact {
	out := f
	if f.Tags != nil {
		out.Tags = append([]string(nil), f.Tags...)
	}
	if f.Embedding != nil {
		out.Embedding = append([]float32(nil), f.Embedding...)
	}
	if f.Metadata != nil {
		m := make(map[string]any, len(f.Metadata))
		for k, v := range f.Metadata {
			m[k] = v
		}
		out.Metadata = m
	}
	return out
}
