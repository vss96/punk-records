package memory

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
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
	keys      map[string]keyRecord // by name
}

var _ store.Store = (*Store)(nil)

// Close does nothing: an in-memory Store holds no external resources.
func (s *Store) Close() error { return nil }

// New constructs an empty in-memory Store.
func New() *Store {
	return &Store{
		companies: make(map[uuid.UUID]domain.Company),
		units:     make(map[uuid.UUID]domain.Unit),
		teams:     make(map[uuid.UUID]domain.Team),
		functions: make(map[uuid.UUID]domain.Function),
		facts:     make(map[uuid.UUID]factRecord),
		keys:      make(map[string]keyRecord),
	}
}

func (s *Store) InsertFact(_ context.Context, nf domain.NewFact, supersedeID *uuid.UUID) (*domain.Fact, error) {
	return s.addFact(nf, supersedeID, domain.StatusActive)
}

func (s *Store) ProposeFact(_ context.Context, nf domain.NewFact, supersedeID *uuid.UUID) (*domain.Fact, error) {
	return s.addFact(nf, supersedeID, domain.StatusProposed)
}

// addFact stores nf with the given status, active or proposed. An active fact
// supersedes supersedeID, if set, and a proposed one only names it.
func (s *Store) addFact(nf domain.NewFact, supersedeID *uuid.UUID, status domain.FactStatus) (*domain.Fact, error) {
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
		CreatedByKey:    nf.CreatedByKey,
		Confidence:      nf.Confidence,
		Status:          status,
		ExpiresAt:       nf.ExpiresAt,
		Sources:         nf.Sources,
		EmbeddingModel:  nf.Embedding.Model(),
		EmbeddingDim:    nf.Embedding.Dim(),
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	f = cloneFact(f)

	if supersedeID != nil {
		old, err := s.supersedableLocked(*supersedeID, f)
		if err != nil {
			return nil, err
		}
		if status == domain.StatusProposed {
			f.Supersedes = &old.fact.ID
		} else {
			s.retireLocked(old, f.ID, now)
		}
	}

	s.facts[f.ID] = factRecord{fact: f, emb: nf.Embedding}
	out := s.readLocked(f)
	return &out, nil
}

// supersedableLocked returns the fact id, which must be one f may supersede.
func (s *Store) supersedableLocked(id uuid.UUID, f domain.Fact) (factRecord, error) {
	old, ok := s.facts[id]
	if !ok || old.fact.CompanyID != f.CompanyID {
		return factRecord{}, fmt.Errorf("supersedes_fact_id %s: %w", id, domain.ErrNotFound)
	}
	return old, store.CheckSupersedable(id, old.fact.Scope, old.fact.Status, f.Scope)
}

func (s *Store) retireLocked(old factRecord, newID uuid.UUID, now time.Time) {
	old.fact.Status = domain.StatusSuperseded
	old.fact.SupersededBy = &newID
	old.fact.UpdatedAt = now
	s.facts[old.fact.ID] = old
}

func (s *Store) ReviewFact(_ context.Context, companyID, id uuid.UUID, review store.Review) (*domain.Fact, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.facts[id]
	if !ok || rec.fact.CompanyID != companyID {
		return nil, fmt.Errorf("fact %s: %w", id, domain.ErrNotFound)
	}
	now := time.Now().UTC()
	if err := store.CheckReviewable(id, rec.fact.Status, expired(rec.fact, now), review.Approve); err != nil {
		return nil, err
	}
	rec.fact.Status = domain.StatusArchived
	if review.Approve {
		rec.fact.Status = domain.StatusActive
		if rec.fact.Supersedes != nil {
			old, err := s.supersedableLocked(*rec.fact.Supersedes, rec.fact)
			if err != nil {
				return nil, fmt.Errorf("fact %s cannot be approved: %w", id, err)
			}
			s.retireLocked(old, id, now)
		}
	}
	rec.fact.ReviewedAt = &now
	rec.fact.ReviewedByKey = review.ByKey
	rec.fact.UpdatedAt = now
	s.facts[id] = rec
	out := s.readLocked(rec.fact)
	return &out, nil
}

func (s *Store) ListProposals(_ context.Context, companyID uuid.UUID, limit, offset int) ([]domain.Fact, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	now := time.Now().UTC()
	out := []domain.Fact{}
	for _, rec := range s.facts {
		if f := rec.fact; f.CompanyID == companyID && f.Status == domain.StatusProposed && !expired(f, now) {
			out = append(out, s.readLocked(f))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return bytes.Compare(out[i].ID[:], out[j].ID[:]) < 0
	})
	return page(out, limit, offset), nil
}

// page returns up to limit facts, 50 if it isn't positive, from offset on.
func page(facts []domain.Fact, limit, offset int) []domain.Fact {
	if limit <= 0 {
		limit = 50
	}
	facts = facts[min(max(offset, 0), len(facts)):]
	return facts[:min(limit, len(facts))]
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
	if err := store.CheckArchivable(id, rec.fact.Status); err != nil {
		return err
	}
	rec.fact.Status = domain.StatusArchived
	rec.fact.UpdatedAt = time.Now().UTC()
	s.facts[id] = rec
	return nil
}

func (s *Store) VerifyFact(_ context.Context, companyID, id uuid.UUID, v store.Verification) (*domain.Fact, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.facts[id]
	if !ok || rec.fact.CompanyID != companyID {
		return nil, fmt.Errorf("fact %s: %w", id, domain.ErrNotFound)
	}
	now := time.Now().UTC()
	if err := store.CheckVerifiable(id, rec.fact.Status, expired(rec.fact, now), rec.fact.Sources, v.Commits); err != nil {
		return nil, err
	}
	// A new map, so facts already returned to callers don't change.
	commits := maps.Clone(rec.fact.LastVerifiedCommits)
	if commits == nil && len(v.Commits) > 0 {
		commits = make(map[string]string, len(v.Commits))
	}
	maps.Copy(commits, v.Commits)
	rec.fact.LastVerifiedAt = &now
	rec.fact.LastVerifiedBy = v.By
	rec.fact.LastVerifiedAgent = v.Agent
	rec.fact.LastVerifiedCommits = commits
	s.facts[id] = rec
	out := s.readLocked(rec.fact)
	return &out, nil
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

	matched := []domain.Fact{}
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

	return page(matched, filter.Limit, filter.Offset), nil
}

func (s *Store) Search(_ context.Context, params store.SearchQuery) ([]domain.ScoredFact, error) {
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
	combined := []domain.ScoredFact{}
	for _, scope := range params.Scopes {
		combined = append(combined, s.nearestInScopeLocked(params, scope, perScopeLimit)...)
	}
	sort.Slice(combined, func(i, j int) bool { return rankedFirst(combined[i], combined[j]) })
	if len(combined) > limit {
		combined = combined[:limit]
	}
	return combined, nil
}

// nearestInScopeLocked returns up to limit of the facts q matches in exactly
// scope, most similar first, scored with q's weights.
func (s *Store) nearestInScopeLocked(q store.SearchQuery, scope domain.Scope, limit int) []domain.ScoredFact {
	weight := q.Weights.WeightFor(scope.Type())
	status := q.Status
	if status == "" {
		status = domain.StatusActive
	}
	now := time.Now().UTC()
	var out []domain.ScoredFact
	for _, rec := range s.facts {
		f := rec.fact
		if f.CompanyID != q.CompanyID || f.Status != status || expired(f, now) {
			continue
		}
		if f.Scope != scope || !rec.emb.Comparable(q.Query) || !hasAllTags(f.Tags, q.Tags) {
			continue
		}
		sim := rec.emb.CosineSimilarity(q.Query)
		if sim < q.MinSimilarity {
			continue
		}
		verification := 1.0
		if f.LastVerifiedAt == nil {
			verification = q.UnverifiedWeight
		}
		out = append(out, domain.ScoredFact{
			Fact:               s.readLocked(f),
			Similarity:         sim,
			ScopeWeight:        weight,
			VerificationWeight: verification,
			FinalScore:         sim * weight * verification,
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
	if f.Supersedes != nil {
		id := *f.Supersedes
		out.Supersedes = &id
	}
	if f.ReviewedAt != nil {
		at := *f.ReviewedAt
		out.ReviewedAt = &at
	}
	if len(f.Sources) > 0 {
		out.Sources = slices.Clone(f.Sources)
	} else {
		out.Sources = nil
	}
	if f.LastVerifiedAt != nil {
		at := *f.LastVerifiedAt
		out.LastVerifiedAt = &at
	}
	out.LastVerifiedCommits = maps.Clone(f.LastVerifiedCommits)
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
