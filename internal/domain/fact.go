package domain

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"
)

// FactStatus represents the lifecycle state of a stored fact.
type FactStatus string

const (
	StatusActive     FactStatus = "active"
	StatusSuperseded FactStatus = "superseded"
	StatusArchived   FactStatus = "archived"
	// StatusProposed waits for a maintainer, who makes it active or archived
	// (ADR-0021). Searches and listings leave it out.
	StatusProposed FactStatus = "proposed"
)

// Valid reports whether st is a recognized FactStatus.
func (st FactStatus) Valid() bool {
	switch st {
	case StatusActive, StatusSuperseded, StatusArchived, StatusProposed:
		return true
	default:
		return false
	}
}

// DedupMode controls what happens when a very similar fact already exists in the same scope.
type DedupMode string

const (
	DedupAllow     DedupMode = "allow"
	DedupSkip      DedupMode = "skip"
	DedupSupersede DedupMode = "supersede"
)

// Valid reports whether d is a recognized DedupMode.
func (d DedupMode) Valid() bool {
	switch d {
	case DedupAllow, DedupSkip, DedupSupersede:
		return true
	default:
		return false
	}
}

// ParseDedupMode trims raw and returns it as a DedupMode. An empty value means DedupAllow.
func ParseDedupMode(raw string) (DedupMode, error) {
	d := DedupMode(strings.TrimSpace(raw))
	if d == "" {
		return DedupAllow, nil
	}
	if !d.Valid() {
		return "", fmt.Errorf("invalid dedup_mode %q: %w", raw, ErrInvalidInput)
	}
	return d, nil
}

// Confidence is how sure the author of a fact is, in (0, 1]. Build one with ParseConfidence.
type Confidence float32

// DefaultConfidence is used when a caller gives no confidence.
const DefaultConfidence Confidence = 1.0

// ParseConfidence checks raw is in (0, 1]. Zero means "not given" and becomes DefaultConfidence.
func ParseConfidence(raw float32) (Confidence, error) {
	if raw == 0 {
		return DefaultConfidence, nil
	}
	// Written as a positive range check so NaN is rejected too.
	if !(raw > 0 && raw <= 1) {
		return 0, fmt.Errorf("confidence must be in (0, 1], got %v: %w", raw, ErrInvalidInput)
	}
	return Confidence(raw), nil
}

// ScopeWeights configures multiplicative ranking weights per scope in weighted cascade search.
type ScopeWeights struct {
	Team     float64 `json:"team"`
	Unit     float64 `json:"unit"`
	Function float64 `json:"function"`
	Company  float64 `json:"company"`
}

// DefaultScopeWeights returns the standard weights prioritizing closer team context.
func DefaultScopeWeights() ScopeWeights {
	return ScopeWeights{
		Team:     1.00,
		Unit:     0.90,
		Function: 0.85,
		Company:  0.78,
	}
}

// UniformScopeWeights weighs every scope equally, so ranking is by similarity alone.
func UniformScopeWeights() ScopeWeights {
	return ScopeWeights{Team: 1, Unit: 1, Function: 1, Company: 1}
}

// Validate reports ErrInvalidInput unless every weight is finite and non-negative.
func (w ScopeWeights) Validate() error {
	for _, v := range []float64{w.Team, w.Unit, w.Function, w.Company} {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return fmt.Errorf("scope weights must be finite and non-negative, got %+v: %w", w, ErrInvalidInput)
		}
	}
	return nil
}

// DefaultUnverifiedWeight multiplies the score of a fact nobody has verified.
// It is a smaller step than any between the default scope weights, so it never
// reverses scope order between equally similar facts (ADR-0017).
const DefaultUnverifiedWeight = 0.95

// WeightFor returns the configured weight for the given scope.
func (w ScopeWeights) WeightFor(scope ScopeType) float64 {
	switch scope {
	case ScopeTeam:
		return w.Team
	case ScopeUnit:
		return w.Unit
	case ScopeFunction:
		return w.Function
	case ScopeCompany:
		return w.Company
	default:
		return 0
	}
}

// Fact is a stored piece of knowledge as read back from a store, with its org
// provenance. It does not carry the embedding vector itself: only the model and
// dimensions it was embedded with. NewFact is the write-side counterpart.
//
// Fact's JSON form keeps the flat scope_type/team_id/unit_id/function_id fields,
// and decoding it rejects any combination that breaks the single-scope rule.
type Fact struct {
	ID              uuid.UUID
	CompanyID       uuid.UUID
	Scope           Scope
	ScopeSlug       string
	Content         string
	Summary         string
	Tags            []string
	Metadata        map[string]any
	SourceSessionID string
	SourceAgent     string
	CreatedBy       string // claimed by the caller
	CreatedByKey    string // the named API key it was written with, if any (ADR-0021)
	Confidence      Confidence
	Status          FactStatus
	SupersededBy    *uuid.UUID
	ExpiresAt       *time.Time
	EmbeddingModel  string
	EmbeddingDim    int
	CreatedAt       time.Time
	UpdatedAt       time.Time

	// Supersedes is the fact a proposed one replaces once it is approved. It is
	// kept after the review, and nil for a fact that was never proposed.
	Supersedes *uuid.UUID
	// ReviewedAt is when a proposed fact was approved or rejected, and
	// ReviewedByKey the named key that did, or empty for PUNK_API_KEY.
	ReviewedAt    *time.Time
	ReviewedByKey string

	// Sources are the evidence the author gave. They never change.
	Sources []Source
	// LastVerifiedAt is nil until an agent verifies the fact (ADR-0017).
	LastVerifiedAt    *time.Time
	LastVerifiedBy    string
	LastVerifiedAgent string
	// LastVerifiedCommits maps a repository to the commit it was last checked
	// at. A verification without a commit leaves its repository's entry as is.
	LastVerifiedCommits map[string]string
}

// factJSON is Fact's wire form.
type factJSON struct {
	ID              uuid.UUID      `json:"id"`
	CompanyID       uuid.UUID      `json:"company_id"`
	ScopeType       ScopeType      `json:"scope_type"`
	TeamID          *uuid.UUID     `json:"team_id,omitempty"`
	UnitID          *uuid.UUID     `json:"unit_id,omitempty"`
	FunctionID      *uuid.UUID     `json:"function_id,omitempty"`
	ScopeSlug       string         `json:"scope_slug,omitempty"`
	Content         string         `json:"content"`
	Summary         string         `json:"summary,omitempty"`
	Tags            []string       `json:"tags,omitempty"`
	Metadata        map[string]any `json:"metadata,omitempty"`
	SourceSessionID string         `json:"source_session_id,omitempty"`
	SourceAgent     string         `json:"source_agent,omitempty"`
	CreatedBy       string         `json:"created_by,omitempty"`
	CreatedByKey    string         `json:"created_by_key,omitempty"`
	Confidence      Confidence     `json:"confidence"`
	Status          FactStatus     `json:"status"`
	SupersededBy    *uuid.UUID     `json:"superseded_by,omitempty"`
	ExpiresAt       *time.Time     `json:"expires_at,omitempty"`
	EmbeddingModel  string         `json:"embedding_model"`
	EmbeddingDim    int            `json:"embedding_dim"`
	CreatedAt       time.Time      `json:"created_at"`
	UpdatedAt       time.Time      `json:"updated_at"`

	Supersedes    *uuid.UUID `json:"supersedes_fact_id,omitempty"`
	ReviewedAt    *time.Time `json:"reviewed_at,omitempty"`
	ReviewedByKey string     `json:"reviewed_by_key,omitempty"`

	Sources             []Source          `json:"sources,omitempty"`
	LastVerifiedAt      *time.Time        `json:"last_verified_at,omitempty"`
	LastVerifiedBy      string            `json:"last_verified_by,omitempty"`
	LastVerifiedAgent   string            `json:"last_verified_agent,omitempty"`
	LastVerifiedCommits map[string]string `json:"last_verified_commits,omitempty"`
}

// MarshalJSON encodes f in its flat wire form.
func (f Fact) MarshalJSON() ([]byte, error) {
	teamID, unitID, functionID := f.Scope.Columns()
	return json.Marshal(factJSON{
		ID:              f.ID,
		CompanyID:       f.CompanyID,
		ScopeType:       f.Scope.Type(),
		TeamID:          teamID,
		UnitID:          unitID,
		FunctionID:      functionID,
		ScopeSlug:       f.ScopeSlug,
		Content:         f.Content,
		Summary:         f.Summary,
		Tags:            f.Tags,
		Metadata:        f.Metadata,
		SourceSessionID: f.SourceSessionID,
		SourceAgent:     f.SourceAgent,
		CreatedBy:       f.CreatedBy,
		CreatedByKey:    f.CreatedByKey,
		Confidence:      f.Confidence,
		Status:          f.Status,
		SupersededBy:    f.SupersededBy,
		ExpiresAt:       f.ExpiresAt,
		EmbeddingModel:  f.EmbeddingModel,
		EmbeddingDim:    f.EmbeddingDim,
		CreatedAt:       f.CreatedAt,
		UpdatedAt:       f.UpdatedAt,

		Supersedes:    f.Supersedes,
		ReviewedAt:    f.ReviewedAt,
		ReviewedByKey: f.ReviewedByKey,

		Sources:             f.Sources,
		LastVerifiedAt:      f.LastVerifiedAt,
		LastVerifiedBy:      f.LastVerifiedBy,
		LastVerifiedAgent:   f.LastVerifiedAgent,
		LastVerifiedCommits: f.LastVerifiedCommits,
	})
}

// UnmarshalJSON decodes f from its flat wire form, rejecting an invalid scope.
func (f *Fact) UnmarshalJSON(data []byte) error {
	var w factJSON
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	scope, err := ScopeFromColumns(w.ScopeType, w.TeamID, w.UnitID, w.FunctionID)
	if err != nil {
		return fmt.Errorf("decode fact %s: %w", w.ID, err)
	}
	*f = Fact{
		ID:              w.ID,
		CompanyID:       w.CompanyID,
		Scope:           scope,
		ScopeSlug:       w.ScopeSlug,
		Content:         w.Content,
		Summary:         w.Summary,
		Tags:            w.Tags,
		Metadata:        w.Metadata,
		SourceSessionID: w.SourceSessionID,
		SourceAgent:     w.SourceAgent,
		CreatedBy:       w.CreatedBy,
		CreatedByKey:    w.CreatedByKey,
		Confidence:      w.Confidence,
		Status:          w.Status,
		SupersededBy:    w.SupersededBy,
		ExpiresAt:       w.ExpiresAt,
		EmbeddingModel:  w.EmbeddingModel,
		EmbeddingDim:    w.EmbeddingDim,
		CreatedAt:       w.CreatedAt,
		UpdatedAt:       w.UpdatedAt,

		Supersedes:    w.Supersedes,
		ReviewedAt:    w.ReviewedAt,
		ReviewedByKey: w.ReviewedByKey,

		Sources:             w.Sources,
		LastVerifiedAt:      w.LastVerifiedAt,
		LastVerifiedBy:      w.LastVerifiedBy,
		LastVerifiedAgent:   w.LastVerifiedAgent,
		LastVerifiedCommits: w.LastVerifiedCommits,
	}
	return nil
}

// NewFact is a fact ready to be written to a store. Every field is already
// validated: the service builds NewFacts only from parsed input. A store
// assigns the ID, sets the status, and stamps the timestamps.
type NewFact struct {
	CompanyID       uuid.UUID
	Scope           Scope
	Content         string
	Summary         string
	Tags            []string
	Metadata        map[string]any
	SourceSessionID string
	SourceAgent     string
	CreatedBy       string
	CreatedByKey    string
	Confidence      Confidence
	ExpiresAt       *time.Time
	Sources         []Source
	Embedding       Embedding
}

// ScoredFact pairs a Fact with its semantic similarity and weighted cascade
// rank score: FinalScore is Similarity * ScopeWeight * VerificationWeight.
type ScoredFact struct {
	Fact        Fact    `json:"fact"`
	Similarity  float64 `json:"similarity"`
	ScopeWeight float64 `json:"scope_weight"`
	// VerificationWeight is 1 for a verified fact, and for any fact found by
	// duplicate detection, which ranks by similarity alone.
	VerificationWeight float64 `json:"verification_weight"`
	FinalScore         float64 `json:"final_score"`
}

// StoreFactInput is the raw request to persist a new fact, as it arrives over HTTP or MCP.
type StoreFactInput struct {
	Context          CallerContext  `json:"context"`
	ScopeType        ScopeType      `json:"scope_type,omitempty"`
	Content          string         `json:"content"`
	Summary          string         `json:"summary,omitempty"`
	Tags             []string       `json:"tags,omitempty"`
	Metadata         map[string]any `json:"metadata,omitempty"`
	Sources          []Source       `json:"sources,omitempty"`
	Confidence       float32        `json:"confidence,omitempty"`
	TTLHours         *int           `json:"ttl_hours,omitempty"`
	SupersedesFactID *uuid.UUID     `json:"supersedes_fact_id,omitempty"`
	DedupMode        DedupMode      `json:"dedup_mode,omitempty"`
}

// StoreFactResult describes the outcome of StoreFact, including deduplication or supersede info.
// Fact is proposed rather than active if it waits for review; a proposal has
// superseded nothing yet, so SupersededID is nil and Fact.Supersedes is set.
type StoreFactResult struct {
	Fact            Fact         `json:"fact"`
	Deduplicated    bool         `json:"deduplicated"`
	SupersededID    *uuid.UUID   `json:"superseded_id,omitempty"`
	SimilarExisting []ScoredFact `json:"similar_existing,omitempty"`
}

// NearDuplicates returns the similar facts left next to the stored one:
// SimilarExisting without the fact this write superseded or proposes to. It is empty for a
// deduplicated write, which stored nothing. The list may be incomplete, and a
// fact in it may have been retired since the search that found it.
func (r StoreFactResult) NearDuplicates() []ScoredFact {
	if r.Deduplicated {
		return nil
	}
	var out []ScoredFact
	for _, s := range r.SimilarExisting {
		superseded := r.SupersededID != nil && s.Fact.ID == *r.SupersededID ||
			r.Fact.Supersedes != nil && s.Fact.ID == *r.Fact.Supersedes
		if !superseded {
			out = append(out, s)
		}
	}
	return out
}

// SearchFactsInput is the raw request for a weighted cascade semantic fact search.
type SearchFactsInput struct {
	Context       CallerContext `json:"context"`
	Query         string        `json:"query"`
	Scopes        []ScopeType   `json:"scopes,omitempty"`
	TeamOnly      bool          `json:"team_only,omitempty"`
	Tags          []string      `json:"tags,omitempty"`
	Limit         int           `json:"limit,omitempty"`
	MinSimilarity *float64      `json:"min_similarity,omitempty"`
	Weights       *ScopeWeights `json:"weights,omitempty"`
	// UnverifiedWeight, in [0, 1], replaces DefaultUnverifiedWeight; 1 turns it off.
	UnverifiedWeight *float64 `json:"unverified_weight,omitempty"`
}

// ListFactsInput is the raw request for listing active facts in a scope.
type ListFactsInput struct {
	Context   CallerContext `json:"context"`
	ScopeType ScopeType     `json:"scope_type,omitempty"`
	Tag       string        `json:"tag,omitempty"`
	Limit     int           `json:"limit,omitempty"`
	Offset    int           `json:"offset,omitempty"`
}

// ListProposalsInput is the raw request for a company's facts that wait for review.
type ListProposalsInput struct {
	Context CallerContext `json:"context"`
	Limit   int           `json:"limit,omitempty"`
	Offset  int           `json:"offset,omitempty"`
}
