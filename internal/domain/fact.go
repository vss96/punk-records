package domain

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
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
)

// Valid reports whether st is a recognized FactStatus.
func (st FactStatus) Valid() bool {
	switch st {
	case StatusActive, StatusSuperseded, StatusArchived:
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
	CreatedBy       string
	Confidence      Confidence
	Status          FactStatus
	SupersededBy    *uuid.UUID
	ExpiresAt       *time.Time
	EmbeddingModel  string
	EmbeddingDim    int
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// Provenance describes in one line how far to trust f: when it was stored and
// how long before now, by whom, through which agent, and the author's
// confidence when it is below 1. For example:
//
//	stored 2026-12-12 (12d ago) by alice via claude-code, confidence 0.6
//
// Unset parts are left out. It is always a single line, whatever the author
// and agent names hold.
func (f Fact) Provenance(now time.Time) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "stored %s (%s)", f.CreatedAt.UTC().Format(time.DateOnly), age(now.Sub(f.CreatedAt)))
	if by := oneLine(f.CreatedBy); by != "" {
		sb.WriteString(" by " + by)
	}
	if agent := oneLine(f.SourceAgent); agent != "" {
		sb.WriteString(" via " + agent)
	}
	if f.Confidence < 1 {
		sb.WriteString(", confidence " + strconv.FormatFloat(float64(f.Confidence), 'g', -1, 32))
	}
	return sb.String()
}

// age renders d in whole days. A clock skewed into the future reads as
// under a day.
func age(d time.Duration) string {
	days := int(d / (24 * time.Hour))
	if days < 1 {
		return "<1d ago"
	}
	return fmt.Sprintf("%dd ago", days)
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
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
	Confidence      Confidence     `json:"confidence"`
	Status          FactStatus     `json:"status"`
	SupersededBy    *uuid.UUID     `json:"superseded_by,omitempty"`
	ExpiresAt       *time.Time     `json:"expires_at,omitempty"`
	EmbeddingModel  string         `json:"embedding_model"`
	EmbeddingDim    int            `json:"embedding_dim"`
	CreatedAt       time.Time      `json:"created_at"`
	UpdatedAt       time.Time      `json:"updated_at"`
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
		Confidence:      f.Confidence,
		Status:          f.Status,
		SupersededBy:    f.SupersededBy,
		ExpiresAt:       f.ExpiresAt,
		EmbeddingModel:  f.EmbeddingModel,
		EmbeddingDim:    f.EmbeddingDim,
		CreatedAt:       f.CreatedAt,
		UpdatedAt:       f.UpdatedAt,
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
		Confidence:      w.Confidence,
		Status:          w.Status,
		SupersededBy:    w.SupersededBy,
		ExpiresAt:       w.ExpiresAt,
		EmbeddingModel:  w.EmbeddingModel,
		EmbeddingDim:    w.EmbeddingDim,
		CreatedAt:       w.CreatedAt,
		UpdatedAt:       w.UpdatedAt,
	}
	return nil
}

// NewFact is a fact ready to be written to a store. Every field is already
// validated: the service builds NewFacts only from parsed input. A store
// assigns the ID, sets the status to active, and stamps the timestamps.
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
	Confidence      Confidence
	ExpiresAt       *time.Time
	Embedding       Embedding
}

// ScoredFact pairs a Fact with its semantic similarity and weighted cascade rank score.
type ScoredFact struct {
	Fact        Fact    `json:"fact"`
	Similarity  float64 `json:"similarity"`
	ScopeWeight float64 `json:"scope_weight"`
	FinalScore  float64 `json:"final_score"`
}

// StoreFactInput is the raw request to persist a new fact, as it arrives over HTTP or MCP.
type StoreFactInput struct {
	Context          CallerContext  `json:"context"`
	ScopeType        ScopeType      `json:"scope_type,omitempty"`
	Content          string         `json:"content"`
	Summary          string         `json:"summary,omitempty"`
	Tags             []string       `json:"tags,omitempty"`
	Metadata         map[string]any `json:"metadata,omitempty"`
	Confidence       float32        `json:"confidence,omitempty"`
	TTLHours         *int           `json:"ttl_hours,omitempty"`
	SupersedesFactID *uuid.UUID     `json:"supersedes_fact_id,omitempty"`
	DedupMode        DedupMode      `json:"dedup_mode,omitempty"`
}

// StoreFactResult describes the outcome of StoreFact, including deduplication or supersede info.
type StoreFactResult struct {
	Fact            Fact         `json:"fact"`
	Deduplicated    bool         `json:"deduplicated"`
	SupersededID    *uuid.UUID   `json:"superseded_id,omitempty"`
	SimilarExisting []ScoredFact `json:"similar_existing,omitempty"`
}

// NearDuplicates returns the similar facts that are still active next to the
// stored one: SimilarExisting without the fact this write superseded. It is
// empty for a deduplicated write, which stored nothing.
func (r StoreFactResult) NearDuplicates() []ScoredFact {
	if r.Deduplicated {
		return nil
	}
	var out []ScoredFact
	for _, s := range r.SimilarExisting {
		if r.SupersededID == nil || s.Fact.ID != *r.SupersededID {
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
}

// ListFactsInput is the raw request for listing active facts in a scope.
type ListFactsInput struct {
	Context   CallerContext `json:"context"`
	ScopeType ScopeType     `json:"scope_type,omitempty"`
	Tag       string        `json:"tag,omitempty"`
	Limit     int           `json:"limit,omitempty"`
	Offset    int           `json:"offset,omitempty"`
}
