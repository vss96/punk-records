package eval

import (
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/embedder"
)

func load(t *testing.T) *Set {
	t.Helper()
	set, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	return set
}

// unitOf returns the unit slug of a team in set, or "".
func unitOf(set *Set, team string) string {
	for _, u := range set.Org.Units {
		for _, tm := range u.Teams {
			if tm.Slug == team {
				return u.Slug
			}
		}
	}
	return ""
}

// A query whose fact its caller can never see, or a key that names nothing,
// would lower every score without a ranking being wrong.
func TestSetIsAnswerable(t *testing.T) {
	set := load(t)
	facts := make(map[string]Fact, len(set.Facts))
	for _, f := range set.Facts {
		if _, ok := facts[f.Key]; ok {
			t.Errorf("fact key %q is used twice", f.Key)
		}
		facts[f.Key] = f
	}

	seen := map[Kind]bool{}
	for _, q := range set.Queries {
		seen[q.Kind] = true
		if !slices.Contains(queryKinds, q.Kind) {
			t.Errorf("query %q has unknown kind %q", q.Query, q.Kind)
		}
		if q.Kind == None {
			if q.Want != "" {
				t.Errorf("query %q of kind none wants %q", q.Query, q.Want)
			}
			continue
		}
		f, ok := facts[q.Want]
		if !ok {
			t.Errorf("query %q wants unknown fact %q", q.Query, q.Want)
			continue
		}
		visible := map[domain.ScopeType]string{
			domain.ScopeTeam:     q.Team,
			domain.ScopeUnit:     unitOf(set, q.Team),
			domain.ScopeFunction: q.Function,
			domain.ScopeCompany:  set.Org.Company.Slug,
		}
		if visible[f.ScopeType] != f.ScopeSlug {
			t.Errorf("query %q: a %s/%s caller cannot see %s, in %s %s", q.Query, q.Team, q.Function, f.Key, f.ScopeType, f.ScopeSlug)
		}
		if isTeam := f.ScopeType == domain.ScopeTeam; q.Kind == Broader && isTeam || q.Kind == Override && !isTeam {
			t.Errorf("query %q of kind %s wants %s, a %s fact", q.Query, q.Kind, f.Key, f.ScopeType)
		}
		if q.Kind == Current && !f.Verified {
			t.Errorf("query %q of kind current wants %s, which is not verified", q.Query, f.Key)
		}
	}
	for _, k := range queryKinds {
		if !seen[k] {
			t.Errorf("no query of kind %s", k)
		}
	}

	seen = map[Kind]bool{}
	for _, p := range set.Pairs {
		seen[p.Kind] = true
		if !slices.Contains(pairKinds, p.Kind) || p.A == "" || p.B == "" {
			t.Errorf("bad pair %+v", p)
		}
	}
	for _, k := range pairKinds {
		if !seen[k] {
			t.Errorf("no pair of kind %s", k)
		}
	}
}

func TestScoreOf(t *testing.T) {
	res := func(k Kind, rank int, keys ...string) Result {
		return Result{Query: Query{Kind: k}, Rank: rank, Keys: keys}
	}
	results := []Result{
		res(Exact, 1), res(Exact, 2), res(Broader, 6), res(Broader, 0),
		res(None, 0), res(None, 0, "noise"),
	}
	check := func(name string, got, want Score) {
		t.Helper()
		if got.N != want.N || got.Top1 != want.Top1 || got.Top5 != want.Top5 || math.Abs(got.MRR-want.MRR) > 1e-9 {
			t.Errorf("%s = %+v, want %+v", name, got, want)
		}
	}
	check("all", ScoreOf(results), Score{N: 4, Top1: .25, Top5: .5, MRR: (1 + .5 + 1.0/6) / 4})
	check("exact", ScoreOf(results, Exact), Score{N: 2, Top1: .5, Top5: 1, MRR: .75})
	check("none", ScoreOf(results, None), Score{})
	if got := SilentShare(results); got != .5 {
		t.Errorf("SilentShare = %v, want 0.5", got)
	}
}

// localhash only matches words, so this checks the runner, not search quality.
func TestRunner(t *testing.T) {
	ctx := context.Background()
	set := &Set{
		Org: load(t).Org,
		Facts: []Fact{
			{Key: "team", ScopeType: domain.ScopeTeam, ScopeSlug: "checkout", Content: "alpha beta gamma"},
			{Key: "company", ScopeType: domain.ScopeCompany, ScopeSlug: "acme", Content: "alpha beta delta"},
			{Key: "sibling", ScopeType: domain.ScopeTeam, ScopeSlug: "refunds", Content: "alpha beta delta epsilon"},
			{Key: "stale", ScopeType: domain.ScopeUnit, ScopeSlug: "payments", Content: "omega sigma theta old"},
			{Key: "checked", ScopeType: domain.ScopeUnit, ScopeSlug: "payments", Content: "omega sigma theta new", Verified: true},
		},
		Queries: []Query{
			{Kind: Broader, Team: "checkout", Query: "alpha beta delta", Want: "company"},
			{Kind: Current, Team: "checkout", Query: "omega sigma theta", Want: "checked"},
		},
	}
	r, err := NewRunner(ctx, set, embedder.NewLocalHash(256))
	if err != nil {
		t.Fatal(err)
	}
	search := func(s Settings) []Result {
		t.Helper()
		res, err := r.Search(ctx, s)
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range res {
			if slices.Contains(q.Keys, "sibling") {
				t.Errorf("%q returned a sibling team's fact", q.Query.Query)
			}
		}
		return res
	}

	if got := search(Settings{}); got[0].Rank != 1 || got[1].Rank != 1 {
		t.Errorf("ranks = %d, %d, want 1, 1", got[0].Rank, got[1].Rank)
	}
	if got := search(Settings{Weights: &domain.ScopeWeights{Team: 1, Unit: .1, Function: .1, Company: .1}}); got[0].Rank != 2 {
		t.Errorf("with a tiny company weight, rank = %d, want 2", got[0].Rank)
	}
	one := 1.0
	if got := search(Settings{MinSimilarity: &one}); got[1].Rank != 0 || len(got[1].Keys) != 0 {
		t.Errorf("with a floor of 1, got %+v, want nothing", got[1])
	}
}

func TestWriteReport(t *testing.T) {
	ctx := context.Background()
	r, err := NewRunner(ctx, load(t), embedder.NewLocalHash(256))
	if err != nil {
		t.Fatal(err)
	}
	var sb strings.Builder
	if err := r.WriteReport(ctx, &sb, true); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Model localhash-v1-256", "Search, production settings", "Ranking weights", "Similarity floor",
		"Duplicate threshold (0.92 in use)", "Queries whose fact did not come first", "Pair similarities",
	} {
		if !strings.Contains(sb.String(), want) {
			t.Errorf("report lacks %q", want)
		}
	}
}

// failOnce fails its first write and accepts the rest.
type failOnce struct{ failed bool }

func (w *failOnce) Write(p []byte) (int, error) {
	if !w.failed {
		w.failed = true
		return 0, errors.New("write failed")
	}
	return len(p), nil
}

func TestWriteReportReturnsEarlyWriteError(t *testing.T) {
	ctx := context.Background()
	r, err := NewRunner(ctx, load(t), embedder.NewLocalHash(256))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.WriteReport(ctx, &failOnce{}, false); err == nil {
		t.Error("got nil, want the first write's error")
	}
}
