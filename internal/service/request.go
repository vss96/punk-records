package service

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/vss96/punk-records/internal/domain"
)

// maxTTLHours caps ttl_hours at 100 years, well inside time.Duration's range
// (about 292 years), so a huge TTL can never overflow into a past expiry.
const maxTTLHours = 100 * 365 * 24

// storeFactRequest is a StoreFactInput whose fields have all been checked.
type storeFactRequest struct {
	content    string
	summary    string
	scopeType  domain.ScopeType // empty: default to the caller's team
	tags       []string
	confidence domain.Confidence
	dedupMode  domain.DedupMode
	expiresAt  *time.Time
	sources    []domain.Source
}

// textToEmbed is what gets embedded for the fact: the summary, if any, then the content.
func (r storeFactRequest) textToEmbed() string { return textToEmbed(r.summary, r.content) }

func textToEmbed(summary, content string) string {
	if summary != "" {
		return summary + "\n" + content
	}
	return content
}

// parseStoreFact checks every field of in that does not need the store, so the
// rest of StoreFact only ever handles valid values. now anchors ttl_hours.
func parseStoreFact(in domain.StoreFactInput, now time.Time) (storeFactRequest, error) {
	req := storeFactRequest{
		content: strings.TrimSpace(in.Content),
		summary: strings.TrimSpace(in.Summary),
		tags:    normalizeTags(in.Tags),
	}
	if req.content == "" {
		return storeFactRequest{}, fmt.Errorf("fact content is required: %w", domain.ErrInvalidInput)
	}
	if err := in.RejectSecrets(); err != nil {
		return storeFactRequest{}, err
	}
	if strings.TrimSpace(string(in.ScopeType)) != "" {
		t, err := domain.ParseScopeType(string(in.ScopeType))
		if err != nil {
			return storeFactRequest{}, err
		}
		req.scopeType = t
	}
	var err error
	if req.sources, err = domain.ParseSources(in.Sources); err != nil {
		return storeFactRequest{}, err
	}
	if req.confidence, err = domain.ParseConfidence(in.Confidence); err != nil {
		return storeFactRequest{}, err
	}
	if req.dedupMode, err = domain.ParseDedupMode(string(in.DedupMode)); err != nil {
		return storeFactRequest{}, err
	}
	if in.TTLHours != nil {
		hours := *in.TTLHours
		if hours <= 0 || hours > maxTTLHours {
			return storeFactRequest{}, fmt.Errorf("ttl_hours must be in [1, %d], got %d: %w", maxTTLHours, hours, domain.ErrInvalidInput)
		}
		exp := now.Add(time.Duration(hours) * time.Hour)
		req.expiresAt = &exp
	}
	return req, nil
}

// searchRequest is a SearchFactsInput whose fields have all been checked and defaulted.
type searchRequest struct {
	query            string
	scopeTypes       []domain.ScopeType // distinct; empty means the caller's whole path
	tags             []string
	limit            int
	minSimilarity    float64
	weights          domain.ScopeWeights
	unverifiedWeight float64
}

// parseSearch checks and defaults every field of in that does not need the store.
func parseSearch(in domain.SearchFactsInput) (searchRequest, error) {
	req := searchRequest{
		query:            strings.TrimSpace(in.Query),
		tags:             normalizeTags(in.Tags),
		limit:            clamp(in.Limit, defaultSearchLimit, maxSearchLimit),
		minSimilarity:    DefaultMinSimilarity,
		weights:          domain.DefaultScopeWeights(),
		unverifiedWeight: domain.DefaultUnverifiedWeight,
	}
	if req.query == "" {
		return searchRequest{}, fmt.Errorf("search query is required: %w", domain.ErrInvalidInput)
	}
	seen := make(map[domain.ScopeType]bool, len(in.Scopes))
	for _, raw := range in.Scopes {
		t, err := domain.ParseScopeType(string(raw))
		if err != nil {
			return searchRequest{}, err
		}
		if !seen[t] {
			seen[t] = true
			req.scopeTypes = append(req.scopeTypes, t)
		}
	}
	if in.MinSimilarity != nil {
		m := *in.MinSimilarity
		// Weighting assumes non-negative similarity (ADR-0002), so the floor lives in [0, 1].
		if math.IsNaN(m) || m < 0 || m > 1 {
			return searchRequest{}, fmt.Errorf("min_similarity must be in [0, 1], got %v: %w", m, domain.ErrInvalidInput)
		}
		req.minSimilarity = m
	}
	if in.Weights != nil {
		if err := in.Weights.Validate(); err != nil {
			return searchRequest{}, err
		}
		req.weights = *in.Weights
	}
	if in.UnverifiedWeight != nil {
		w := *in.UnverifiedWeight
		// Written as a positive range check so NaN is rejected too.
		if !(w >= 0 && w <= 1) {
			return searchRequest{}, fmt.Errorf("unverified_weight must be in [0, 1], got %v: %w", w, domain.ErrInvalidInput)
		}
		req.unverifiedWeight = w
	}
	return req, nil
}

// listFactsRequest is a ListFactsInput whose fields have all been checked and defaulted.
type listFactsRequest struct {
	scopeType domain.ScopeType // empty: default to the caller's team
	tag       string
	limit     int
	offset    int
}

// parseListFacts checks and defaults every field of in that does not need the store.
func parseListFacts(in domain.ListFactsInput) (listFactsRequest, error) {
	var scopeType domain.ScopeType
	if strings.TrimSpace(string(in.ScopeType)) != "" {
		t, err := domain.ParseScopeType(string(in.ScopeType))
		if err != nil {
			return listFactsRequest{}, err
		}
		scopeType = t
	}
	return listFactsRequest{
		scopeType: scopeType,
		tag:       strings.TrimSpace(in.Tag),
		limit:     clamp(in.Limit, defaultListLimit, maxListLimit),
		offset:    max(in.Offset, 0),
	}, nil
}

// clamp returns def when n is not positive and hi when n is above hi.
func clamp(n, def, hi int) int {
	if n <= 0 {
		return def
	}
	return min(n, hi)
}

// normalizeTags trims tags and drops empty and repeated ones, keeping first-seen order.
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
	if len(out) == 0 {
		return nil
	}
	return out
}
