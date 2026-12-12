package domain

import (
	"time"

	"github.com/google/uuid"
)

// ScopeType identifies the level of the matrix hierarchy a fact belongs to.
type ScopeType string

const (
	ScopeTeam     ScopeType = "team"
	ScopeUnit     ScopeType = "unit"
	ScopeFunction ScopeType = "function"
	ScopeCompany  ScopeType = "company"
)

// Valid reports whether s is a recognized ScopeType.
func (s ScopeType) Valid() bool {
	switch s {
	case ScopeTeam, ScopeUnit, ScopeFunction, ScopeCompany:
		return true
	default:
		return false
	}
}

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

// Fact represents a piece of knowledge stored with its vector embedding and org provenance.
type Fact struct {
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
	Confidence      float32        `json:"confidence"`
	Status          FactStatus     `json:"status"`
	SupersededBy    *uuid.UUID     `json:"superseded_by,omitempty"`
	ExpiresAt       *time.Time     `json:"expires_at,omitempty"`
	Embedding       []float32      `json:"-"`
	EmbeddingModel  string         `json:"embedding_model"`
	EmbeddingDim    int            `json:"embedding_dim"`
	CreatedAt       time.Time      `json:"created_at"`
	UpdatedAt       time.Time      `json:"updated_at"`
}

// ScoredFact pairs a Fact with its semantic similarity and weighted cascade rank score.
type ScoredFact struct {
	Fact        Fact    `json:"fact"`
	Similarity  float64 `json:"similarity"`
	ScopeWeight float64 `json:"scope_weight"`
	FinalScore  float64 `json:"final_score"`
}

// StoreFactInput captures parameters to persist a new fact.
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

// SearchFactsInput captures parameters for weighted cascade semantic fact search.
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

// ListFactsInput captures parameters for listing active facts in a scope.
type ListFactsInput struct {
	Context   CallerContext `json:"context"`
	ScopeType ScopeType     `json:"scope_type,omitempty"`
	Tag       string        `json:"tag,omitempty"`
	Limit     int           `json:"limit,omitempty"`
	Offset    int           `json:"offset,omitempty"`
}
