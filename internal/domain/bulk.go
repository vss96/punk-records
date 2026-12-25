package domain

import (
	"fmt"

	"github.com/google/uuid"
)

// MaxBatchFacts is how many facts one batch request may store or re-embed.
const MaxBatchFacts = 100

// DefaultBatchFacts is how many facts the CLI stores or re-embeds per request.
// It fills every slot of a hosted provider, and a provider that takes one text
// at a time, each just within its 30-second timeout, still finishes a batch
// before the client gives up.
const DefaultBatchFacts = 8

// StoredFact says what became of one fact of a batch. FactID is the existing
// fact when Deduplicated.
type StoredFact struct {
	FactID       uuid.UUID  `json:"fact_id"`
	Status       FactStatus `json:"status"`
	Deduplicated bool       `json:"deduplicated"`
	SupersededID *uuid.UUID `json:"superseded_id,omitempty"`
}

// BatchError is the failure that ended a batch of facts early. The facts before
// Index were stored, and those after it were not.
type BatchError struct {
	Index int
	Err   error
}

func (e *BatchError) Error() string { return fmt.Sprintf("fact #%d: %v", e.Index+1, e.Err) }
func (e *BatchError) Unwrap() error { return e.Err }

// ReembedInput is the raw request to embed a company's facts again with the
// embedding model now in use.
type ReembedInput struct {
	Context CallerContext `json:"context"`
	Limit   int           `json:"limit,omitempty"`
	// DryRun only counts.
	DryRun bool `json:"dry_run,omitempty"`
}

// ReembedResult reports one batch of re-embedding.
type ReembedResult struct {
	Model      string `json:"model"`
	Dimensions int    `json:"dimensions"`
	Reembedded int    `json:"reembedded"`
	// Remaining counts the facts still embedded with another model.
	Remaining int `json:"remaining"`
}
