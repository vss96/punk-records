// Package eval scores search quality on a fixed set of facts and queries, so
// a change to ranking, thresholds, or the embedding model can be measured
// rather than guessed (ADR-0018).
package eval

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/orgsync"
)

//go:embed data/org.yaml data/*.jsonl
var dataFS embed.FS

// Kind groups queries by what they test, or pairs by how their facts relate.
type Kind string

const (
	// Queries.
	Paraphrase Kind = "paraphrase" // asks for a fact in different words
	Exact      Kind = "exact"      // names an error code, flag, or other identifier
	Broader    Kind = "broader"    // the answer is a unit, function, or company fact
	Override   Kind = "override"   // a team fact and a broader one both match; the team's wins
	Current    Kind = "current"    // a verified fact and an unverified, outdated one disagree
	None       Kind = "none"       // no fact answers it

	// Pairs.
	Duplicate Kind = "duplicate" // the same claim in other words
	Update    Kind = "update"    // the same subject with a new value
	Distinct  Kind = "distinct"  // similar wording, different subjects
)

var (
	queryKinds = []Kind{Paraphrase, Exact, Broader, Override, Current, None}
	pairKinds  = []Kind{Duplicate, Update, Distinct}
)

// Fact is a fact to store before searching. Key names it in queries.
type Fact struct {
	Key       string           `json:"key"`
	ScopeType domain.ScopeType `json:"scope_type"`
	ScopeSlug string           `json:"scope_slug"`
	Content   string           `json:"content"`
	Verified  bool             `json:"verified,omitempty"`
}

// Query is a search by a caller in Team and Function. Want is the key of the
// fact it should find, empty for kind None.
type Query struct {
	Kind     Kind   `json:"kind"`
	Team     string `json:"team"`
	Function string `json:"function"`
	Query    string `json:"query"`
	Want     string `json:"want,omitempty"`
}

// Pair is two fact texts that could be stored one after the other.
type Pair struct {
	Kind Kind   `json:"kind"`
	A    string `json:"a"`
	B    string `json:"b"`
}

// Set is everything one evaluation runs on.
type Set struct {
	Org     *orgsync.OrgSpec
	Facts   []Fact
	Queries []Query
	Pairs   []Pair
}

// Load returns the test set built into the package.
func Load() (*Set, error) {
	raw, err := dataFS.ReadFile("data/org.yaml")
	if err != nil {
		return nil, err
	}
	set := &Set{}
	if set.Org, err = orgsync.Parse(raw); err != nil {
		return nil, fmt.Errorf("org.yaml: %w", err)
	}
	if set.Facts, err = readLines[Fact]("facts.jsonl"); err != nil {
		return nil, err
	}
	if set.Queries, err = readLines[Query]("queries.jsonl"); err != nil {
		return nil, err
	}
	if set.Pairs, err = readLines[Pair]("pairs.jsonl"); err != nil {
		return nil, err
	}
	return set, nil
}

func readLines[T any](name string) ([]T, error) {
	raw, err := dataFS.ReadFile("data/" + name)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var out []T
	for {
		var v T
		if err := dec.Decode(&v); errors.Is(err, io.EOF) {
			return out, nil
		} else if err != nil {
			return nil, fmt.Errorf("%s, entry %d: %w", name, len(out)+1, err)
		}
		out = append(out, v)
	}
}
