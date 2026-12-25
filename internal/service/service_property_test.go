package service

import (
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/vss96/punk-records/internal/domain"
	"pgregory.net/rapid"
)

// failer is the part of *testing.T and *rapid.T the fixtures need.
type failer interface {
	Helper()
	Fatalf(format string, args ...any)
}

// The org built by setupTestService.
var (
	unitOfTeam = map[string]string{"checkout": "payments", "ledger": "payments", "onboarding": "growth"}
	teams      = []string{"checkout", "ledger", "onboarding"}
	functions  = []string{"engineering", "product"}
	vocabulary = strings.Fields("postgres pool deploy canary rollout pager oncall schema migration cache ttl retry budget")
	tagPool    = []string{"db", "ops", "infra"}
)

// genCaller draws a caller somewhere in the acme org: always a company, usually a team, sometimes a function.
func genCaller() *rapid.Generator[domain.CallerContext] {
	return rapid.Custom(func(t *rapid.T) domain.CallerContext {
		c := domain.CallerContext{CompanySlug: "acme", SessionID: "prop-session"}
		switch rapid.IntRange(0, 3).Draw(t, "position") {
		case 0: // unit only
			c.UnitSlug = rapid.SampledFrom([]string{"payments", "growth"}).Draw(t, "unit")
		case 1: // company only
		default:
			c.TeamSlug = rapid.SampledFrom(teams).Draw(t, "team")
		}
		if rapid.Bool().Draw(t, "has function") {
			c.FunctionSlug = rapid.SampledFrom(functions).Draw(t, "function")
		}
		return c
	})
}

// path lists the (scope type, slug) pairs on a caller's path.
func path(c domain.CallerContext) map[domain.ScopeType]string {
	p := map[domain.ScopeType]string{domain.ScopeCompany: "acme"}
	if c.TeamSlug != "" {
		p[domain.ScopeTeam] = c.TeamSlug
		p[domain.ScopeUnit] = unitOfTeam[c.TeamSlug]
	} else if c.UnitSlug != "" {
		p[domain.ScopeUnit] = c.UnitSlug
	}
	if c.FunctionSlug != "" {
		p[domain.ScopeFunction] = c.FunctionSlug
	}
	return p
}

func genContent() *rapid.Generator[string] {
	return rapid.Custom(func(t *rapid.T) string {
		words := rapid.SliceOfN(rapid.SampledFrom(vocabulary), 2, 5).Draw(t, "words")
		return strings.Join(words, " ")
	})
}

// seedFacts stores a random batch of facts, each by a random caller into a scope on that caller's path.
func seedFacts(t *rapid.T, svc *Service) {
	ctx := context.Background()
	for i := range rapid.IntRange(0, 25).Draw(t, "fact count") {
		_ = i
		caller := genCaller().Draw(t, "author")
		types := make([]domain.ScopeType, 0, 4)
		for typ := range path(caller) {
			types = append(types, typ)
		}
		slices.Sort(types)
		in := domain.StoreFactInput{
			Context:   caller,
			ScopeType: rapid.SampledFrom(types).Draw(t, "scope"),
			Content:   genContent().Draw(t, "content"),
			Tags:      rapid.SliceOfNDistinct(rapid.SampledFrom(tagPool), 0, 2, func(s string) string { return s }).Draw(t, "tags"),
		}
		if _, err := svc.StoreFact(ctx, in); err != nil {
			t.Fatalf("StoreFact(%+v): %v", in, err)
		}
	}
}

// Every search answer is well formed: within the limit, ranked by
// similarity * weight, above the similarity floor, carrying the requested
// tags, and drawn only from scopes on the caller's path. The last point is
// team isolation: a team never sees a sibling team's facts.
func TestSearchResultsAreWellFormed(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		svc := setupTestService(t)
		seedFacts(t, svc)

		caller := genCaller().Draw(t, "searcher")
		in := domain.SearchFactsInput{
			Context:  caller,
			Query:    genContent().Draw(t, "query"),
			TeamOnly: caller.TeamSlug != "" && rapid.IntRange(0, 4).Draw(t, "team only?") == 0,
			Tags:     rapid.SliceOfNDistinct(rapid.SampledFrom(tagPool), 0, 1, func(s string) string { return s }).Draw(t, "tags"),
			Limit:    rapid.IntRange(0, 15).Draw(t, "limit"),
		}
		allowed := path(caller)
		if !in.TeamOnly && rapid.Bool().Draw(t, "explicit scopes?") {
			var onPath []domain.ScopeType
			for typ := range allowed {
				onPath = append(onPath, typ)
			}
			slices.Sort(onPath)
			in.Scopes = rapid.SliceOfNDistinct(rapid.SampledFrom(onPath), 1, len(onPath), func(s domain.ScopeType) domain.ScopeType { return s }).Draw(t, "scopes")
			for typ := range allowed {
				if !slices.Contains(in.Scopes, typ) {
					delete(allowed, typ)
				}
			}
		}
		if in.TeamOnly {
			allowed = map[domain.ScopeType]string{domain.ScopeTeam: caller.TeamSlug}
		}
		minSim := DefaultMinSimilarity
		if rapid.Bool().Draw(t, "custom floor?") {
			minSim = rapid.Float64Range(0, 1).Draw(t, "min similarity")
			in.MinSimilarity = &minSim
		}
		weights := domain.DefaultScopeWeights()
		if rapid.Bool().Draw(t, "custom weights?") {
			w := rapid.Float64Range(0, 2)
			weights = domain.ScopeWeights{Team: w.Draw(t, "team w"), Unit: w.Draw(t, "unit w"), Function: w.Draw(t, "function w"), Company: w.Draw(t, "company w")}
			in.Weights = &weights
		}

		res, err := svc.SearchFacts(context.Background(), in)
		if err != nil {
			t.Fatalf("SearchFacts(%+v): %v", in, err)
		}
		limit := clamp(in.Limit, defaultSearchLimit, maxSearchLimit)
		if len(res) > limit {
			t.Fatalf("%d results, limit %d", len(res), limit)
		}
		seen := map[string]bool{}
		for i, r := range res {
			f := r.Fact
			switch {
			case seen[f.ID.String()]:
				t.Fatalf("result %d repeats %s", i, f.ID)
			case allowed[f.Scope.Type()] != f.ScopeSlug:
				t.Fatalf("result %d is in %s:%s, outside the caller's searched path %v", i, f.Scope.Type(), f.ScopeSlug, allowed)
			case r.Similarity < minSim:
				t.Fatalf("result %d similarity %v below floor %v", i, r.Similarity, minSim)
			case r.ScopeWeight != weights.WeightFor(f.Scope.Type()):
				t.Fatalf("result %d weight %v, want %v", i, r.ScopeWeight, weights.WeightFor(f.Scope.Type()))
			case r.VerificationWeight != domain.DefaultUnverifiedWeight:
				t.Fatalf("result %d verification weight %v, want %v: nothing here is verified", i, r.VerificationWeight, domain.DefaultUnverifiedWeight)
			case math.Abs(r.FinalScore-r.Similarity*r.ScopeWeight*r.VerificationWeight) > 1e-12:
				t.Fatalf("result %d final score %v != %v * %v * %v", i, r.FinalScore, r.Similarity, r.ScopeWeight, r.VerificationWeight)
			case i > 0 && r.FinalScore > res[i-1].FinalScore:
				t.Fatalf("result %d (%v) ranks above result %d (%v)", i, r.FinalScore, i-1, res[i-1].FinalScore)
			}
			for _, tag := range in.Tags {
				if !slices.Contains(f.Tags, tag) {
					t.Fatalf("result %d lacks required tag %q: %v", i, tag, f.Tags)
				}
			}
			seen[f.ID.String()] = true
		}
	})
}

// A fact is always found by searching its own words in its own scope.
func TestStoredFactIsFoundByItsOwnContent(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		ctx := context.Background()
		svc := setupTestService(t)
		seedFacts(t, svc)

		caller := genCaller().Draw(t, "author")
		var types []domain.ScopeType
		for typ := range path(caller) {
			types = append(types, typ)
		}
		slices.Sort(types)
		scope := rapid.SampledFrom(types).Draw(t, "scope")
		content := genContent().Draw(t, "content")
		stored, err := svc.StoreFact(ctx, domain.StoreFactInput{Context: caller, ScopeType: scope, Content: content})
		if err != nil {
			t.Fatalf("StoreFact: %v", err)
		}

		floor := 0.999
		res, err := svc.SearchFacts(ctx, domain.SearchFactsInput{Context: caller, Query: content, Scopes: []domain.ScopeType{scope}, Limit: maxSearchLimit, MinSimilarity: &floor})
		if err != nil {
			t.Fatalf("SearchFacts: %v", err)
		}
		if !slices.ContainsFunc(res, func(r domain.ScoredFact) bool { return r.Fact.ID == stored.Fact.ID }) {
			t.Fatalf("fact %q in %s not found by its own content; got %d results", content, scope, len(res))
		}
	})
}

// Storing the same fact twice with dedup_mode=skip returns the first fact and stores nothing new.
// With dedup_mode=supersede the new fact replaces the old one.
func TestDedupModes(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		ctx := context.Background()
		svc := setupTestService(t)
		caller := domain.CallerContext{CompanySlug: "acme", TeamSlug: rapid.SampledFrom(teams).Draw(t, "team")}
		in := domain.StoreFactInput{Context: caller, Content: genContent().Draw(t, "content")}

		first, err := svc.StoreFact(ctx, in)
		if err != nil {
			t.Fatalf("first StoreFact: %v", err)
		}
		in.DedupMode = domain.DedupSkip
		again, err := svc.StoreFact(ctx, in)
		if err != nil || !again.Deduplicated || again.Fact.ID != first.Fact.ID {
			t.Fatalf("skip: got %+v, %v; want the first fact back", again, err)
		}

		in.DedupMode = domain.DedupSupersede
		replaced, err := svc.StoreFact(ctx, in)
		if err != nil || replaced.Deduplicated || replaced.SupersededID == nil || *replaced.SupersededID != first.Fact.ID {
			t.Fatalf("supersede: got %+v, %v; want a new fact superseding the first", replaced, err)
		}
		listed, err := svc.ListFacts(ctx, domain.ListFactsInput{Context: caller, ScopeType: domain.ScopeTeam})
		if err != nil || len(listed) != 1 || listed[0].ID != replaced.Fact.ID {
			t.Fatalf("active team facts: %v, %v; want only the replacement", listed, err)
		}
	})
}

// Malformed store requests fail with ErrInvalidInput and store nothing.
func TestInvalidStoreRequestsAreRejected(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		ctx := context.Background()
		svc := setupTestService(t)
		caller := domain.CallerContext{CompanySlug: "acme", TeamSlug: "checkout"}
		in := domain.StoreFactInput{Context: caller, Content: "valid content"}

		switch rapid.IntRange(0, 5).Draw(t, "defect") {
		case 0:
			in.Content = rapid.StringMatching(`[ \t\n]*`).Draw(t, "blank content")
		case 1:
			in.Confidence = rapid.OneOf(rapid.Float32Range(-5, -0.0001), rapid.Float32Range(1.0001, 5), rapid.Just(float32(math.NaN()))).Draw(t, "confidence")
		case 2:
			ttl := rapid.OneOf(rapid.IntRange(math.MinInt32, 0), rapid.IntRange(maxTTLHours+1, math.MaxInt)).Draw(t, "ttl hours")
			in.TTLHours = &ttl
		case 3:
			in.ScopeType = domain.ScopeType(rapid.StringMatching(`[a-z]{1,8}`).Filter(func(s string) bool { return !domain.ScopeType(s).Valid() }).Draw(t, "scope"))
		case 4:
			in.DedupMode = domain.DedupMode(rapid.StringMatching(`[a-z]{1,8}`).Filter(func(s string) bool { return !domain.DedupMode(s).Valid() }).Draw(t, "dedup mode"))
		case 5:
			in.ScopeType = domain.ScopeFunction // caller has no function
		}
		if _, err := svc.StoreFact(ctx, in); !errors.Is(err, domain.ErrInvalidInput) {
			t.Fatalf("StoreFact(%+v): want ErrInvalidInput, got %v", in, err)
		}
		for _, sc := range []domain.ScopeType{domain.ScopeTeam, domain.ScopeUnit, domain.ScopeCompany} {
			listed, err := svc.ListFacts(ctx, domain.ListFactsInput{Context: caller, ScopeType: sc})
			if err != nil || len(listed) != 0 {
				t.Fatalf("after a rejected store, %s has %d facts (%v)", sc, len(listed), err)
			}
		}
	})
}

// Malformed search requests fail with ErrInvalidInput.
func TestInvalidSearchRequestsAreRejected(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		svc := setupTestService(t)
		in := domain.SearchFactsInput{Context: domain.CallerContext{CompanySlug: "acme"}, Query: "postgres"}
		switch rapid.IntRange(0, 4).Draw(t, "defect") {
		case 0:
			in.Query = rapid.StringMatching(`[ \t]*`).Draw(t, "blank query")
		case 1:
			m := rapid.OneOf(rapid.Float64Range(-10, -1e-9), rapid.Float64Range(1+1e-9, 10), rapid.Just(math.NaN())).Draw(t, "min similarity")
			in.MinSimilarity = &m
		case 2:
			w := domain.DefaultScopeWeights()
			w.Unit = rapid.OneOf(rapid.Float64Range(-10, -1e-9), rapid.Just(math.Inf(1)), rapid.Just(math.NaN())).Draw(t, "unit weight")
			in.Weights = &w
		case 3:
			in.Scopes = []domain.ScopeType{"squad"}
		case 4:
			in.TeamOnly = true // caller has no team
		}
		if _, err := svc.SearchFacts(context.Background(), in); !errors.Is(err, domain.ErrInvalidInput) {
			t.Fatalf("SearchFacts(%+v): want ErrInvalidInput, got %v", in, err)
		}
	})
}

func TestTTLSetsExpiryInTheFuture(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		ctx := context.Background()
		svc := setupTestService(t)
		ttl := rapid.IntRange(1, maxTTLHours).Draw(t, "ttl hours")
		caller := domain.CallerContext{CompanySlug: "acme", TeamSlug: "checkout"}
		res, err := svc.StoreFact(ctx, domain.StoreFactInput{Context: caller, Content: "maintenance window tonight", TTLHours: &ttl})
		if err != nil {
			t.Fatalf("StoreFact: %v", err)
		}
		if exp := res.Fact.ExpiresAt; exp == nil || !exp.After(res.Fact.CreatedAt) {
			t.Fatalf("ttl %dh gave expiry %v for a fact created %v", ttl, exp, res.Fact.CreatedAt)
		}
		listed, err := svc.ListFacts(ctx, domain.ListFactsInput{Context: caller})
		if err != nil || len(listed) != 1 {
			t.Fatalf("fact with %dh TTL not listed: %v, %v", ttl, listed, err)
		}
	})
}

var _ failer = (*testing.T)(nil)
