package memory

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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
	facts     map[uuid.UUID]factRecord
}

// New constructs an empty in-memory Store.
func New() *Store {
	return &Store{
		companies: make(map[uuid.UUID]domain.Company),
		units:     make(map[uuid.UUID]domain.Unit),
		teams:     make(map[uuid.UUID]domain.Team),
		functions: make(map[uuid.UUID]domain.Function),
		facts:     make(map[uuid.UUID]factRecord),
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

func (s *Store) InsertFact(_ context.Context, nf domain.NewFact, supersedeID *uuid.UUID) (*domain.Fact, error) {
	if nf.Scope.IsZero() || nf.Embedding.IsZero() {
		return nil, fmt.Errorf("fact needs a scope and an embedding: %w", domain.ErrInvalidInput)
	}
	// Mirrors the facts.confidence CHECK constraint in PostgreSQL.
	if !(nf.Confidence > 0 && nf.Confidence <= 1) {
		return nil, fmt.Errorf("confidence must be in (0, 1]: %w", domain.ErrInvalidInput)
	}
	meta, err := normalizeMetadata(nf.Metadata)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.checkScopeRefLocked(nf.CompanyID, nf.Scope); err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	f := domain.Fact{
		ID:              uuid.New(),
		CompanyID:       nf.CompanyID,
		Scope:           nf.Scope,
		Content:         nf.Content,
		Summary:         nf.Summary,
		Tags:            nf.Tags,
		Metadata:        meta,
		SourceSessionID: nf.SourceSessionID,
		SourceAgent:     nf.SourceAgent,
		CreatedBy:       nf.CreatedBy,
		Confidence:      nf.Confidence,
		Status:          domain.StatusActive,
		ExpiresAt:       nf.ExpiresAt,
		EmbeddingModel:  nf.Embedding.Model(),
		EmbeddingDim:    nf.Embedding.Dim(),
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	f = cloneFact(f)

	if supersedeID != nil {
		old, ok := s.facts[*supersedeID]
		if !ok || old.fact.CompanyID != f.CompanyID {
			return nil, fmt.Errorf("supersedes_fact_id %s: %w", *supersedeID, domain.ErrNotFound)
		}
		newID := f.ID
		old.fact.Status = domain.StatusSuperseded
		old.fact.SupersededBy = &newID
		old.fact.UpdatedAt = now
		s.facts[old.fact.ID] = old
	}

	s.facts[f.ID] = factRecord{fact: f, emb: nf.Embedding}
	out := s.readLocked(f)
	return &out, nil
}

func (s *Store) GetFact(_ context.Context, companyID, id uuid.UUID) (*domain.Fact, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.facts[id]
	if !ok || rec.fact.CompanyID != companyID {
		return nil, fmt.Errorf("fact %s: %w", id, domain.ErrNotFound)
	}
	out := s.readLocked(rec.fact)
	return &out, nil
}

func (s *Store) ArchiveFact(_ context.Context, companyID, id uuid.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.facts[id]
	if !ok || rec.fact.CompanyID != companyID {
		return fmt.Errorf("fact %s: %w", id, domain.ErrNotFound)
	}
	rec.fact.Status = domain.StatusArchived
	rec.fact.UpdatedAt = time.Now().UTC()
	s.facts[id] = rec
	return nil
}

func (s *Store) ListFacts(_ context.Context, filter store.ListFilter) ([]domain.Fact, error) {
	if filter.Scope.IsZero() {
		return nil, fmt.Errorf("query needs a scope: %w", domain.ErrInvalidInput)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	now := time.Now().UTC()
	status := filter.Status
	if status == "" {
		status = domain.StatusActive
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}

	var matched []domain.Fact
	for _, rec := range s.facts {
		f := rec.fact
		if f.CompanyID != filter.CompanyID || f.Status != status || expired(f, now) {
			continue
		}
		if f.Scope != filter.Scope {
			continue
		}
		if filter.Tag != "" && !hasAllTags(f.Tags, []string{filter.Tag}) {
			continue
		}
		matched = append(matched, s.readLocked(f))
	}
	sort.Slice(matched, func(i, j int) bool { return newerFirst(matched[i], matched[j]) })

	offset := max(filter.Offset, 0)
	if offset >= len(matched) {
		return []domain.Fact{}, nil
	}
	matched = matched[offset:]
	if len(matched) > limit {
		matched = matched[:limit]
	}
	return matched, nil
}

func (s *Store) FindSimilarInScope(_ context.Context, params store.SimilarScopeQuery) ([]domain.ScoredFact, error) {
	if params.Query.IsZero() {
		return nil, fmt.Errorf("query embedding is required: %w", domain.ErrInvalidInput)
	}
	if params.Scope.IsZero() {
		return nil, fmt.Errorf("query needs a scope: %w", domain.ErrInvalidInput)
	}
	limit := params.Limit
	if limit <= 0 {
		limit = 5
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	results := s.nearestInScopeLocked(params.CompanyID, params.Scope, params.Query, nil, params.MinSimilarity, limit, 1.0)
	return results, nil
}

func (s *Store) SearchCascade(_ context.Context, params store.CascadeSearchQuery) ([]domain.ScoredFact, error) {
	if len(params.Scopes) == 0 {
		return []domain.ScoredFact{}, nil
	}
	if params.Query.IsZero() {
		return nil, fmt.Errorf("query embedding is required: %w", domain.ErrInvalidInput)
	}
	for _, scope := range params.Scopes {
		if scope.IsZero() {
			return nil, fmt.Errorf("query needs a scope: %w", domain.ErrInvalidInput)
		}
	}
	limit, perScopeLimit := params.Limits()

	s.mu.RLock()
	defer s.mu.RUnlock()
	var combined []domain.ScoredFact
	for _, scope := range params.Scopes {
		weight := params.Weights.WeightFor(scope.Type())
		combined = append(combined, s.nearestInScopeLocked(params.CompanyID, scope, params.Query, params.Tags, params.MinSimilarity, perScopeLimit, weight)...)
	}
	sort.Slice(combined, func(i, j int) bool { return rankedFirst(combined[i], combined[j]) })
	if len(combined) > limit {
		combined = combined[:limit]
	}
	return combined, nil
}

// nearestInScopeLocked returns up to limit visible facts in exactly scope whose
// similarity to query is at least minSim and which carry every tag in tags,
// most similar first, scored with the given scope weight.
func (s *Store) nearestInScopeLocked(companyID uuid.UUID, scope domain.Scope, query domain.Embedding, tags []string, minSim float64, limit int, weight float64) []domain.ScoredFact {
	now := time.Now().UTC()
	var out []domain.ScoredFact
	for _, rec := range s.facts {
		f := rec.fact
		if f.CompanyID != companyID || f.Status != domain.StatusActive || expired(f, now) {
			continue
		}
		if f.Scope != scope || !rec.emb.Comparable(query) || !hasAllTags(f.Tags, tags) {
			continue
		}
		sim := rec.emb.CosineSimilarity(query)
		if sim < minSim {
			continue
		}
		out = append(out, domain.ScoredFact{
			Fact:        s.readLocked(f),
			Similarity:  sim,
			ScopeWeight: weight,
			FinalScore:  sim * weight,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Similarity != out[j].Similarity {
			return out[i].Similarity > out[j].Similarity
		}
		return newerFirst(out[i].Fact, out[j].Fact)
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// factRecord is a stored fact plus the embedding it was indexed with.
type factRecord struct {
	fact domain.Fact
	emb  domain.Embedding
}

// checkScopeRefLocked mirrors PostgreSQL's composite foreign keys: the company
// must exist and a team, unit, or function scope must name an entity of that company.
func (s *Store) checkScopeRefLocked(companyID uuid.UUID, scope domain.Scope) error {
	if _, ok := s.companies[companyID]; !ok {
		return fmt.Errorf("company %s: %w", companyID, domain.ErrNotFound)
	}
	id, ok := scope.EntityID()
	if !ok {
		return nil
	}
	var owner uuid.UUID
	var found bool
	switch scope.Type() {
	case domain.ScopeTeam:
		var t domain.Team
		t, found = s.teams[id]
		owner = t.CompanyID
	case domain.ScopeUnit:
		var u domain.Unit
		u, found = s.units[id]
		owner = u.CompanyID
	case domain.ScopeFunction:
		var fn domain.Function
		fn, found = s.functions[id]
		owner = fn.CompanyID
	}
	if !found || owner != companyID {
		return fmt.Errorf("%s: %w", scope, domain.ErrNotFound)
	}
	return nil
}

// readLocked returns a caller-owned copy of f with its scope slug filled in.
func (s *Store) readLocked(f domain.Fact) domain.Fact {
	out := cloneFact(f)
	out.ScopeSlug = s.scopeSlugLocked(f.CompanyID, f.Scope)
	return out
}

func (s *Store) scopeSlugLocked(companyID uuid.UUID, scope domain.Scope) string {
	id, _ := scope.EntityID()
	switch scope.Type() {
	case domain.ScopeTeam:
		return s.teams[id].Slug
	case domain.ScopeUnit:
		return s.units[id].Slug
	case domain.ScopeFunction:
		return s.functions[id].Slug
	case domain.ScopeCompany:
		return s.companies[companyID].Slug
	}
	return ""
}

func expired(f domain.Fact, now time.Time) bool {
	return f.ExpiresAt != nil && !f.ExpiresAt.After(now)
}

// newerFirst orders facts newest first, breaking ties by ID like PostgreSQL's ORDER BY created_at DESC, id.
func newerFirst(a, b domain.Fact) bool {
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.After(b.CreatedAt)
	}
	return bytes.Compare(a.ID[:], b.ID[:]) < 0
}

// rankedFirst orders cascade results by final score, then newest first.
func rankedFirst(a, b domain.ScoredFact) bool {
	if a.FinalScore != b.FinalScore {
		return a.FinalScore > b.FinalScore
	}
	return newerFirst(a.Fact, b.Fact)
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

// normalizeMetadata round-trips metadata through JSON so the memory store
// matches PostgreSQL's JSONB representation and isolates nested caller values.
func normalizeMetadata(in map[string]any) (map[string]any, error) {
	if len(in) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return nil, fmt.Errorf("marshal metadata: %w", err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("unmarshal metadata: %w", err)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func cloneFact(f domain.Fact) domain.Fact {
	out := f
	if len(f.Tags) > 0 {
		out.Tags = append([]string(nil), f.Tags...)
	} else {
		out.Tags = nil
	}
	if len(f.Metadata) > 0 {
		out.Metadata = cloneMap(f.Metadata)
	} else {
		out.Metadata = nil
	}
	if f.ExpiresAt != nil {
		exp := *f.ExpiresAt
		out.ExpiresAt = &exp
	}
	if f.SupersededBy != nil {
		id := *f.SupersededBy
		out.SupersededBy = &id
	}
	return out
}

func cloneMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = cloneValue(v)
	}
	return out
}

func cloneValue(v any) any {
	switch val := v.(type) {
	case map[string]any:
		return cloneMap(val)
	case []any:
		out := make([]any, len(val))
		for i, el := range val {
			out[i] = cloneValue(el)
		}
		return out
	default:
		return val
	}
}
