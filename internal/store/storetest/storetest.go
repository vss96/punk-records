// Package storetest is the contract every store.Store adapter must meet.
// Each adapter's tests call Run, so the in-memory store and PostgreSQL are
// held to the same behaviour: example tests for the org hierarchy and fact
// lifecycle, plus a rapid model-based test that drives a random sequence of
// writes and reads and checks every read against a simple reference model.
package storetest

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/store"
	"pgregory.net/rapid"
)

// Dim is the embedding dimension the suite uses. A PostgreSQL store under
// test should be opened with this dimension so its HNSW index covers the
// suite's vectors.
const Dim = 4

const (
	mainModel  = "storetest-bin4"
	otherModel = "storetest-other-bin4"
)

// Run checks st against the store contract. Tests create companies with
// unique slugs, so st may be shared with other tests and other runs.
func Run(t *testing.T, st store.Store) {
	t.Run("OrgHierarchy", func(t *testing.T) { testOrgHierarchy(t, st) })
	t.Run("OrgReferencesStayInsideCompany", func(t *testing.T) { testOrgIsolation(t, st) })
	t.Run("OrgInputIsValidated", func(t *testing.T) { testOrgInput(t, st) })
	t.Run("ResolveContext", func(t *testing.T) { testResolveContext(t, st) })
	t.Run("InsertAndGetFact", func(t *testing.T) { testInsertAndGet(t, st) })
	t.Run("InsertRejectsInvalidFacts", func(t *testing.T) { testInsertRejects(t, st) })
	t.Run("Supersede", func(t *testing.T) { testSupersede(t, st) })
	t.Run("ConcurrentSupersedesHaveOneWinner", func(t *testing.T) { testConcurrentSupersede(t, st) })
	t.Run("ArchiveAndMissingFacts", func(t *testing.T) { testArchive(t, st) })
	t.Run("SourcesAndVerification", func(t *testing.T) { testVerify(t, st) })
	t.Run("VerifyRacesRetirement", func(t *testing.T) { testVerifyRace(t, st) })
	t.Run("ConcurrentReviewsHaveOneWinner", func(t *testing.T) { testConcurrentReviews(t, st) })
	t.Run("APIKeys", func(t *testing.T) { testAPIKeys(t, st) })
	t.Run("ReplaceEmbeddings", func(t *testing.T) { testReplaceEmbeddings(t, st) })
	t.Run("EqualScoresRankNewestFirst", func(t *testing.T) { testTieBreak(t, st) })
	t.Run("InvalidAndExtremeQueries", func(t *testing.T) { testQueryEdgeCases(t, st) })
	t.Run("BroadScopesDoNotCrowdOutNarrowOnes", func(t *testing.T) { testNoCrowding(t, st) })
	t.Run("MatchesModel", func(t *testing.T) { rapid.Check(t, func(rt *rapid.T) { runModel(rt, st) }) })
}

// org is a small matrix hierarchy: two units, three teams, two functions.
type org struct {
	company   domain.Company
	units     []domain.Unit
	teams     []domain.Team
	functions []domain.Function
}

// newOrg creates acme-like org entities under a company with a unique slug.
func newOrg(tb failer, st store.Store) org {
	tb.Helper()
	ctx := context.Background()
	must := func(err error) {
		tb.Helper()
		if err != nil {
			tb.Fatalf("seed org: %v", err)
		}
	}
	co, err := st.UpsertCompany(ctx, "storetest-"+uuid.NewString(), "Store Test Co")
	must(err)
	o := org{company: *co}
	for _, slug := range []string{"payments", "growth"} {
		u, err := st.UpsertUnit(ctx, co.Slug, slug, slug)
		must(err)
		o.units = append(o.units, *u)
	}
	for _, tu := range []struct{ slug, unit int }{{0, 0}, {1, 0}, {2, 1}} {
		slug := []string{"checkout", "refunds", "onboarding"}[tu.slug]
		tm, err := st.UpsertTeam(ctx, co.Slug, o.units[tu.unit].Slug, slug, slug)
		must(err)
		o.teams = append(o.teams, *tm)
	}
	for _, slug := range []string{"engineering", "product"} {
		fn, err := st.UpsertFunction(ctx, co.Slug, slug, slug)
		must(err)
		o.functions = append(o.functions, *fn)
	}
	return o
}

// scopes lists every scope in the org, each with its slug.
func (o org) scopes() []scopeWithSlug {
	var out []scopeWithSlug
	for _, t := range o.teams {
		out = append(out, scopeWithSlug{domain.TeamScope(t.ID), t.Slug})
	}
	for _, u := range o.units {
		out = append(out, scopeWithSlug{domain.UnitScope(u.ID), u.Slug})
	}
	for _, f := range o.functions {
		out = append(out, scopeWithSlug{domain.FunctionScope(f.ID), f.Slug})
	}
	return append(out, scopeWithSlug{domain.CompanyScope(), o.company.Slug})
}

// failer is the part of testing.TB and *rapid.T the fixtures need.
type failer interface {
	Helper()
	Fatalf(format string, args ...any)
}

type scopeWithSlug struct {
	scope domain.Scope
	slug  string
}

func embedding(tb failer, model string, vec ...float32) domain.Embedding {
	tb.Helper()
	e, err := domain.NewEmbedding(model, vec, Dim)
	if err != nil {
		tb.Fatalf("embedding %v: %v", vec, err)
	}
	return e
}

func newFact(o org, scope domain.Scope, content string, emb domain.Embedding) domain.NewFact {
	return domain.NewFact{
		CompanyID:  o.company.ID,
		Scope:      scope,
		Content:    content,
		Confidence: domain.DefaultConfidence,
		Embedding:  emb,
	}
}

func insert(tb failer, st store.Store, nf domain.NewFact, supersede *uuid.UUID) domain.Fact {
	tb.Helper()
	f, err := st.InsertFact(context.Background(), nf, supersede)
	if err != nil {
		tb.Fatalf("InsertFact %q: %v", nf.Content, err)
	}
	return *f
}

func testOrgHierarchy(t *testing.T, st store.Store) {
	ctx := context.Background()
	o := newOrg(t, st)

	again, err := st.UpsertCompany(ctx, o.company.Slug, "Renamed Co")
	if err != nil || again.ID != o.company.ID || again.Name != "Renamed Co" {
		t.Fatalf("upsert existing company: got %+v, %v; want same ID, new name", again, err)
	}
	if _, err := st.GetOrgHierarchy(ctx, "storetest-missing-"+uuid.NewString()); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("unknown company: want ErrNotFound, got %v", err)
	}

	res, err := st.ResolveContext(ctx, domain.CallerContext{CompanySlug: o.company.Slug, TeamSlug: "checkout"})
	if err != nil || res.Team == nil || res.Team.ID != o.teams[0].ID || res.Unit == nil || res.Unit.ID != o.units[0].ID || res.Unit.Slug != "payments" {
		t.Fatalf("ResolveContext team checkout: got %+v, %v; want checkout in payments", res, err)
	}

	// Re-upserting a team under another unit moves it.
	moved, err := st.UpsertTeam(ctx, o.company.Slug, o.units[1].Slug, "checkout", "Checkout")
	if err != nil || moved.ID != o.teams[0].ID || moved.UnitID != o.units[1].ID || moved.UnitSlug != "growth" {
		t.Fatalf("move team: got %+v, %v", moved, err)
	}

	h, err := st.GetOrgHierarchy(ctx, o.company.Slug)
	if err != nil {
		t.Fatalf("GetOrgHierarchy: %v", err)
	}
	if got := slugs(h.Units, func(u domain.Unit) string { return u.Slug }); got != "[growth payments]" {
		t.Errorf("units = %s, want sorted [growth payments]", got)
	}
	if got := slugs(h.Teams, func(t domain.Team) string { return t.Slug + "/" + t.UnitSlug }); got != "[checkout/growth onboarding/growth refunds/payments]" {
		t.Errorf("teams = %s", got)
	}
	if got := slugs(h.Functions, func(f domain.Function) string { return f.Slug }); got != "[engineering product]" {
		t.Errorf("functions = %s", got)
	}
}

func slugs[E any](items []E, slug func(E) string) string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = slug(it)
	}
	return fmt.Sprint(out)
}

func testOrgIsolation(t *testing.T, st store.Store) {
	ctx := context.Background()
	a, b := newOrg(t, st), newOrg(t, st)
	if _, err := st.UpsertUnit(ctx, a.company.Slug, "only-in-a", "Only in A"); err != nil {
		t.Fatalf("UpsertUnit only-in-a: %v", err)
	}

	if _, err := st.ResolveContext(ctx, domain.CallerContext{CompanySlug: b.company.Slug, UnitSlug: "only-in-a"}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("another company's unit: want ErrNotFound, got %v", err)
	}
	if _, err := st.UpsertUnit(ctx, "storetest-missing-"+uuid.NewString(), "payments", "Payments"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("unit in unknown company: want ErrNotFound, got %v", err)
	}
	if _, err := st.UpsertTeam(ctx, b.company.Slug, "only-in-a", "intruder", "Intruder"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("team under another company's unit: want ErrNotFound, got %v", err)
	}
	emb := embedding(t, mainModel, 1, 0, 0, 0)
	for _, s := range a.scopes() {
		if _, ok := s.scope.EntityID(); !ok {
			continue
		}
		if _, err := st.InsertFact(ctx, newFact(b, s.scope, "cross-company", emb), nil); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("fact in company B scoped to A's %s: want ErrNotFound, got %v", s.scope, err)
		}
	}
}

func testInsertAndGet(t *testing.T, st store.Store) {
	ctx := context.Background()
	o := newOrg(t, st)
	exp := time.Now().Add(24 * time.Hour).UTC().Truncate(time.Microsecond)
	for _, s := range o.scopes() {
		nf := newFact(o, s.scope, "fact in "+s.scope.String(), embedding(t, mainModel, 1, 1, 0, 0))
		nf.Summary = "summary"
		nf.Tags = []string{"x", "y"}
		nested := map[string]any{"attempt": 2}
		nf.Metadata = map[string]any{"source": "test", "nested": nested}
		nf.SourceSessionID, nf.SourceAgent, nf.CreatedBy, nf.CreatedByKey = "sess", "agent", "alice", "checkout-agents"
		nf.Confidence = 0.5
		nf.ExpiresAt = &exp

		inserted := insert(t, st, nf, nil)
		nested["attempt"] = 99
		inserted.Metadata["nested"].(map[string]any)["attempt"] = 77
		got, err := st.GetFact(ctx, o.company.ID, inserted.ID)
		if err != nil {
			t.Fatalf("GetFact: %v", err)
		}
		if got.Metadata["nested"].(map[string]any)["attempt"] != float64(2) {
			t.Errorf("nested metadata mutated or not JSON-normalized: got %+v", got.Metadata)
		}
		for _, f := range []domain.Fact{inserted, *got} {
			switch {
			case f.Scope != s.scope || f.ScopeSlug != s.slug || f.CompanyID != o.company.ID:
				t.Errorf("scope: got %s/%q, want %s/%q", f.Scope, f.ScopeSlug, s.scope, s.slug)
			case f.Content != nf.Content || f.Summary != "summary" || fmt.Sprint(f.Tags) != "[x y]" || f.Metadata["source"] != "test":
				t.Errorf("content fields: got %+v", f)
			case f.SourceSessionID != "sess" || f.SourceAgent != "agent" || f.CreatedBy != "alice" || f.CreatedByKey != "checkout-agents" || f.Confidence != 0.5:
				t.Errorf("provenance fields: got %+v", f)
			case f.Status != domain.StatusActive || f.SupersededBy != nil || f.ExpiresAt == nil || !f.ExpiresAt.Equal(exp):
				t.Errorf("lifecycle fields: got %+v", f)
			case f.EmbeddingModel != mainModel || f.EmbeddingDim != Dim || f.CreatedAt.IsZero() || f.UpdatedAt.IsZero():
				t.Errorf("embedding and timestamps: got %+v", f)
			}
		}
	}
}

func testInsertRejects(t *testing.T, st store.Store) {
	ctx := context.Background()
	o := newOrg(t, st)
	emb := embedding(t, mainModel, 1, 0, 0, 0)

	cases := map[string]domain.NewFact{
		"zero scope":     newFact(o, domain.Scope{}, "no scope", emb),
		"zero embedding": newFact(o, domain.CompanyScope(), "no embedding", domain.Embedding{}),
		"zero confidence": func() domain.NewFact {
			nf := newFact(o, domain.CompanyScope(), "no confidence", emb)
			nf.Confidence = 0
			return nf
		}(),
	}
	for name, nf := range cases {
		if _, err := st.InsertFact(ctx, nf, nil); !errors.Is(err, domain.ErrInvalidInput) {
			t.Errorf("%s: want ErrInvalidInput, got %v", name, err)
		}
	}
	if _, err := st.InsertFact(ctx, newFact(o, domain.TeamScope(uuid.New()), "unknown team", emb), nil); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown team: want ErrNotFound, got %v", err)
	}
}

func testSupersede(t *testing.T, st store.Store) {
	ctx := context.Background()
	o, other := newOrg(t, st), newOrg(t, st)
	emb := embedding(t, mainModel, 1, 0, 0, 0)
	scope := domain.TeamScope(o.teams[0].ID)

	old := insert(t, st, newFact(o, scope, "pool size is 10", emb), nil)
	replacement := insert(t, st, newFact(o, scope, "pool size is 20", emb), &old.ID)

	got, err := st.GetFact(ctx, o.company.ID, old.ID)
	if err != nil || got.Status != domain.StatusSuperseded || got.SupersededBy == nil || *got.SupersededBy != replacement.ID {
		t.Fatalf("superseded fact: got %+v, %v", got, err)
	}
	if replacement.Status != domain.StatusActive {
		t.Fatalf("replacement status %s, want active", replacement.Status)
	}

	// Superseding a fact of another company fails and stores nothing.
	foreign := insert(t, st, newFact(other, domain.CompanyScope(), "foreign", emb), nil)
	if _, err := st.InsertFact(ctx, newFact(o, scope, "hijack", emb), &foreign.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("supersede another company's fact: want ErrNotFound, got %v", err)
	}
	listed, err := st.ListFacts(ctx, store.ListFilter{CompanyID: o.company.ID, Scope: scope})
	if err != nil || len(listed) != 1 || listed[0].ID != replacement.ID {
		t.Fatalf("after failed supersede, active facts = %v, %v; want only the replacement", ids(listed), err)
	}

	// Only an active fact can be superseded: superseding the old fact again,
	// or an archived one, is ErrConflict, stores nothing, and leaves the
	// target's status and superseded_by untouched.
	archived := insert(t, st, newFact(o, scope, "retired", emb), nil)
	if err := st.ArchiveFact(ctx, o.company.ID, archived.ID); err != nil {
		t.Fatalf("archive: %v", err)
	}
	for name, target := range map[string]domain.Fact{"superseded": old, "archived": archived} {
		if _, err := st.InsertFact(ctx, newFact(o, scope, "late "+name, emb), &target.ID); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("supersede %s fact: want ErrConflict, got %v", name, err)
		}
	}
	if got, err := st.GetFact(ctx, o.company.ID, old.ID); err != nil || got.Status != domain.StatusSuperseded || got.SupersededBy == nil || *got.SupersededBy != replacement.ID {
		t.Errorf("after second supersede, old fact = %+v, %v; want still superseded by %s", got, err, replacement.ID)
	}
	if got, err := st.GetFact(ctx, o.company.ID, archived.ID); err != nil || got.Status != domain.StatusArchived || got.SupersededBy != nil {
		t.Errorf("after superseding archived fact, it is %+v, %v; want archived with no superseded_by", got, err)
	}
	listed, err = st.ListFacts(ctx, store.ListFilter{CompanyID: o.company.ID, Scope: scope})
	if err != nil || len(listed) != 1 || listed[0].ID != replacement.ID {
		t.Errorf("after rejected supersedes, active facts = %v, %v; want only the replacement", ids(listed), err)
	}

	// Only a fact in the new fact's exact scope can be superseded: anything
	// else is ErrInvalidInput, whether the target is a level up, a level down,
	// or a sibling, and leaves the target active with nothing stored.
	for _, target := range o.scopes() {
		victim := insert(t, st, newFact(o, target.scope, "victim", emb), nil)
		for _, from := range o.scopes() {
			if from.scope == target.scope {
				continue
			}
			before, err := st.ListFacts(ctx, store.ListFilter{CompanyID: o.company.ID, Scope: from.scope})
			if err != nil {
				t.Fatalf("list %s: %v", from.scope, err)
			}
			if _, err := st.InsertFact(ctx, newFact(o, from.scope, "cross-scope", emb), &victim.ID); !errors.Is(err, domain.ErrInvalidInput) {
				t.Errorf("supersede %s fact from %s: want ErrInvalidInput, got %v", target.scope, from.scope, err)
			}
			after, err := st.ListFacts(ctx, store.ListFilter{CompanyID: o.company.ID, Scope: from.scope})
			if err != nil || len(after) != len(before) {
				t.Errorf("after rejected cross-scope supersede, %s has %d active facts, %v; want %d", from.scope, len(after), err, len(before))
			}
		}
		if got, err := st.GetFact(ctx, o.company.ID, victim.ID); err != nil || got.Status != domain.StatusActive || got.SupersededBy != nil {
			t.Errorf("after rejected cross-scope supersedes, target = %+v, %v; want still active", got, err)
		}
	}

	// A scope mismatch is reported before the target's status, in every store.
	if _, err := st.InsertFact(ctx, newFact(o, domain.CompanyScope(), "wrong scope", emb), &old.ID); !errors.Is(err, domain.ErrInvalidInput) {
		t.Errorf("supersede a superseded fact from another scope: want ErrInvalidInput, got %v", err)
	}

	// A bad new fact is reported before a bad target, in every store: a scope
	// naming another company's team is ErrNotFound even when the target is
	// also unsupersedable.
	foreignScope := domain.TeamScope(other.teams[0].ID)
	if _, err := st.InsertFact(ctx, newFact(o, foreignScope, "wrong team", emb), &old.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("supersede with another company's team as scope: want ErrNotFound for the scope, got %v", err)
	}
}

func testVerify(t *testing.T, st store.Store) {
	ctx := context.Background()
	o, other := newOrg(t, st), newOrg(t, st)
	emb := embedding(t, mainModel, 1, 0, 0, 0)
	scope := domain.TeamScope(o.teams[0].ID)
	const app, lib = "github.com/acme/app", "github.com/acme/lib"
	c1, c2, c3 := strings.Repeat("1", 40), strings.Repeat("2", 40), strings.Repeat("3", 40)

	nf := newFact(o, scope, "sourced", emb)
	nf.Sources = []domain.Source{{Repo: app, Path: "db.go", Commit: c1}, {Repo: lib, Path: "ü v.go", Commit: c1}, {URL: "https://wiki.test/a?b=c"}}
	want := slices.Clone(nf.Sources)
	f := insert(t, st, nf, nil)
	nf.Sources[0].Path = "mutated"
	f.Sources[1].Path = "mutated"
	got, err := st.GetFact(ctx, o.company.ID, f.ID)
	if err != nil || !slices.Equal(got.Sources, want) || got.LastVerifiedAt != nil || got.LastVerifiedCommits != nil {
		t.Fatalf("stored fact = %+v, %v; want sources %v and never verified", got, err, want)
	}
	if plain := insert(t, st, newFact(o, scope, "plain", emb), nil); plain.Sources != nil {
		t.Errorf("fact without sources has %v, want nil", plain.Sources)
	}

	verify := func(id uuid.UUID, by string, commits map[string]string) (*domain.Fact, error) {
		return st.VerifyFact(ctx, o.company.ID, id, store.Verification{By: by, Agent: by + "-agent", Commits: commits})
	}
	first, err := verify(f.ID, "alice", map[string]string{app: c2, lib: c2})
	if err != nil || first.LastVerifiedAt == nil || first.LastVerifiedBy != "alice" || first.LastVerifiedAgent != "alice-agent" ||
		!maps.Equal(first.LastVerifiedCommits, map[string]string{app: c2, lib: c2}) {
		t.Fatalf("first verification = %+v, %v", first, err)
	}
	if !first.UpdatedAt.Equal(got.UpdatedAt) || first.ScopeSlug != got.ScopeSlug || !slices.Equal(first.Sources, want) {
		t.Errorf("verifying changed the fact itself: %+v, was %+v", first, got)
	}
	// A repository left out keeps its commit, and one that is given moves.
	second, err := verify(f.ID, "bob", map[string]string{app: c3})
	if err != nil || second.LastVerifiedBy != "bob" || second.LastVerifiedAt.Before(*first.LastVerifiedAt) ||
		!maps.Equal(second.LastVerifiedCommits, map[string]string{app: c3, lib: c2}) {
		t.Fatalf("second verification = %+v, %v", second, err)
	}
	if first.LastVerifiedCommits[app] != c2 {
		t.Errorf("a later verification changed a fact already returned: %v", first.LastVerifiedCommits)
	}
	// Without commits, only who and when change.
	if third, err := verify(f.ID, "carol", nil); err != nil || third.LastVerifiedBy != "carol" || !maps.Equal(third.LastVerifiedCommits, second.LastVerifiedCommits) {
		t.Fatalf("verification without commits = %+v, %v", third, err)
	}

	before, _ := st.GetFact(ctx, o.company.ID, f.ID)
	if _, err := verify(f.ID, "eve", map[string]string{"github.com/acme/other": c1}); !errors.Is(err, domain.ErrInvalidInput) {
		t.Errorf("commit for a repository the fact doesn't cite: want ErrInvalidInput, got %v", err)
	}
	if _, err := st.VerifyFact(ctx, other.company.ID, f.ID, store.Verification{By: "eve"}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("verify from another company: want ErrNotFound, got %v", err)
	}
	if after, err := st.GetFact(ctx, o.company.ID, f.ID); err != nil || !after.LastVerifiedAt.Equal(*before.LastVerifiedAt) || after.LastVerifiedBy != "carol" {
		t.Errorf("rejected verifications changed the fact: %+v, %v", after, err)
	}
	if _, err := verify(uuid.New(), "eve", nil); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("verify a missing fact: want ErrNotFound, got %v", err)
	}

	past := time.Now().Add(-time.Hour)
	expiredFact := newFact(o, scope, "expired", emb)
	expiredFact.ExpiresAt = &past
	archived := insert(t, st, newFact(o, scope, "archived", emb), nil)
	if err := st.ArchiveFact(ctx, o.company.ID, archived.ID); err != nil {
		t.Fatal(err)
	}
	superseded := insert(t, st, newFact(o, scope, "superseded", emb), nil)
	insert(t, st, newFact(o, scope, "replacement", emb), &superseded.ID)
	for name, id := range map[string]uuid.UUID{"expired": insert(t, st, expiredFact, nil).ID, "archived": archived.ID, "superseded": superseded.ID} {
		if _, err := verify(id, "eve", nil); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("verify an %s fact: want ErrConflict, got %v", name, err)
		}
	}
}

// Whichever of a verification and an archive or supersede comes first, the fact
// ends up retired, and the verification either succeeds or reports a conflict.
func testVerifyRace(t *testing.T, st store.Store) {
	ctx := context.Background()
	o := newOrg(t, st)
	emb := embedding(t, mainModel, 1, 0, 0, 0)
	scope := domain.TeamScope(o.teams[0].ID)
	for i := range 20 {
		f := insert(t, st, newFact(o, scope, fmt.Sprintf("contended %d", i), emb), nil)
		wantStatus := domain.StatusArchived
		retire := func() error { return st.ArchiveFact(ctx, o.company.ID, f.ID) }
		if i%2 == 1 {
			wantStatus = domain.StatusSuperseded
			retire = func() error {
				_, err := st.InsertFact(ctx, newFact(o, scope, "replacement", emb), &f.ID)
				return err
			}
		}
		var wg sync.WaitGroup
		var verifyErr, retireErr error
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, verifyErr = st.VerifyFact(ctx, o.company.ID, f.ID, store.Verification{By: "alice"})
		}()
		go func() { defer wg.Done(); retireErr = retire() }()
		wg.Wait()
		got, err := st.GetFact(ctx, o.company.ID, f.ID)
		if err != nil {
			t.Fatal(err)
		}
		if retireErr != nil || (verifyErr != nil && !errors.Is(verifyErr, domain.ErrConflict)) ||
			got.Status != wantStatus || (got.LastVerifiedAt != nil) != (verifyErr == nil) {
			t.Fatalf("round %d: verify %v, retire %v, fact %+v", i, verifyErr, retireErr, got)
		}
	}
}

func testConcurrentSupersede(t *testing.T, st store.Store) {
	ctx := context.Background()
	o := newOrg(t, st)
	emb := embedding(t, mainModel, 1, 0, 0, 0)
	scope := domain.TeamScope(o.teams[0].ID)
	old := insert(t, st, newFact(o, scope, "contended", emb), nil)

	// Writers race to supersede the same fact. Exactly one may win; every
	// other one must get ErrConflict and store nothing, or the scope would end
	// up with several "replacements" and the old fact pointing at only one.
	const writers = 8
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		won  []uuid.UUID
		errs []error
	)
	for i := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f, err := st.InsertFact(ctx, newFact(o, scope, fmt.Sprintf("replacement %d", i), emb), &old.ID)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, err)
				return
			}
			won = append(won, f.ID)
		}()
	}
	wg.Wait()

	if len(won) != 1 {
		t.Fatalf("%d of %d concurrent supersedes succeeded, want exactly 1; errors: %v", len(won), writers, errs)
	}
	for _, err := range errs {
		if !errors.Is(err, domain.ErrConflict) {
			t.Errorf("losing supersede: want ErrConflict, got %v", err)
		}
	}
	got, err := st.GetFact(ctx, o.company.ID, old.ID)
	if err != nil || got.Status != domain.StatusSuperseded || got.SupersededBy == nil || *got.SupersededBy != won[0] {
		t.Errorf("contended fact = %+v, %v; want superseded by the winner %s", got, err, won[0])
	}
	listed, err := st.ListFacts(ctx, store.ListFilter{CompanyID: o.company.ID, Scope: scope})
	if err != nil || len(listed) != 1 || listed[0].ID != won[0] {
		t.Errorf("active facts = %v, %v; want only the winner %s", ids(listed), err, won[0])
	}
}

func testArchive(t *testing.T, st store.Store) {
	ctx := context.Background()
	o, other := newOrg(t, st), newOrg(t, st)
	emb := embedding(t, mainModel, 1, 0, 0, 0)
	f := insert(t, st, newFact(o, domain.CompanyScope(), "to archive", emb), nil)

	// Another company sees the fact as missing and cannot archive it.
	if _, err := st.GetFact(ctx, other.company.ID, f.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("get another company's fact: want ErrNotFound, got %v", err)
	}
	if err := st.ArchiveFact(ctx, other.company.ID, f.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("archive another company's fact: want ErrNotFound, got %v", err)
	}
	if got, err := st.GetFact(ctx, o.company.ID, f.ID); err != nil || got.Status != domain.StatusActive {
		t.Fatalf("after a foreign archive: got %+v, %v; want it still active", got, err)
	}

	if err := st.ArchiveFact(ctx, o.company.ID, f.ID); err != nil {
		t.Fatalf("ArchiveFact: %v", err)
	}
	got, err := st.GetFact(ctx, o.company.ID, f.ID)
	if err != nil || got.Status != domain.StatusArchived {
		t.Fatalf("archived fact: got %+v, %v", got, err)
	}
	res, err := st.Search(ctx, store.SearchQuery{
		UnverifiedWeight: 1,
		CompanyID:        o.company.ID, Scopes: []domain.Scope{domain.CompanyScope()}, Query: emb,
		Limit: 10, Weights: domain.DefaultScopeWeights(),
	})
	if err != nil || res == nil || len(res) != 0 {
		t.Fatalf("search after archive: %v (nil=%v), %v; want empty non-nil slice", res, res == nil, err)
	}

	// Archiving an archived fact again is fine: the result is the same.
	if err := st.ArchiveFact(ctx, o.company.ID, f.ID); err != nil {
		t.Errorf("archive an archived fact: %v", err)
	}

	// A superseded fact is already retired and points at its replacement.
	// Archiving it is ErrConflict and leaves that trail as it was.
	old := insert(t, st, newFact(o, domain.CompanyScope(), "old", emb), nil)
	replacement := insert(t, st, newFact(o, domain.CompanyScope(), "new", emb), &old.ID)
	if err := st.ArchiveFact(ctx, o.company.ID, old.ID); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("archive a superseded fact: want ErrConflict, got %v", err)
	}
	if got, err := st.GetFact(ctx, o.company.ID, old.ID); err != nil || got.Status != domain.StatusSuperseded || got.SupersededBy == nil || *got.SupersededBy != replacement.ID {
		t.Errorf("after archiving a superseded fact, it is %+v, %v; want still superseded by %s", got, err, replacement.ID)
	}

	missing := uuid.New()
	if err := st.ArchiveFact(ctx, o.company.ID, missing); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("archive unknown fact: want ErrNotFound, got %v", err)
	}
	if _, err := st.GetFact(ctx, o.company.ID, missing); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("get unknown fact: want ErrNotFound, got %v", err)
	}
}

func testTieBreak(t *testing.T, st store.Store) {
	ctx := context.Background()
	o := newOrg(t, st)
	emb := embedding(t, mainModel, 0, 1, 0, 0)
	first := insert(t, st, newFact(o, domain.CompanyScope(), "first", emb), nil)
	time.Sleep(2 * time.Millisecond) // distinct created_at even at microsecond precision
	second := insert(t, st, newFact(o, domain.CompanyScope(), "second", emb), nil)

	res, err := st.Search(ctx, store.SearchQuery{
		UnverifiedWeight: 1,
		CompanyID:        o.company.ID, Scopes: []domain.Scope{domain.CompanyScope()}, Query: emb,
		Limit: 10, Weights: domain.DefaultScopeWeights(),
	})
	if err != nil || len(res) != 2 || res[0].Fact.ID != second.ID || res[1].Fact.ID != first.ID {
		t.Fatalf("equal scores: got %v, %v; want newest first", scoredIDs(res), err)
	}
	listed, err := st.ListFacts(ctx, store.ListFilter{CompanyID: o.company.ID, Scope: domain.CompanyScope()})
	if err != nil || len(listed) != 2 || listed[0].ID != second.ID {
		t.Fatalf("list: got %v, %v; want newest first", ids(listed), err)
	}

	// Ties are broken before a scope's candidate limit cuts, so the newest of
	// several identical facts survives the cut.
	for i := range 4 {
		time.Sleep(2 * time.Millisecond)
		second = insert(t, st, newFact(o, domain.CompanyScope(), fmt.Sprintf("later %d", i), emb), nil)
	}
	cut, err := st.Search(ctx, store.SearchQuery{
		UnverifiedWeight: 1,
		CompanyID:        o.company.ID, Scopes: []domain.Scope{domain.CompanyScope()}, Query: emb,
		PerScopeLimit: 1, Limit: 10, Weights: domain.DefaultScopeWeights(),
	})
	if err != nil || len(cut) != 1 || cut[0].Fact.ID != second.ID {
		t.Fatalf("per-scope limit 1: got %v, %v; want the newest fact", scoredIDs(cut), err)
	}
	similar, err := st.Search(ctx, store.SimilarInScopeQuery(o.company.ID, domain.CompanyScope(), emb, 0, 1))
	if err != nil || len(similar) != 1 || similar[0].Fact.ID != second.ID {
		t.Fatalf("similar, limit 1: got %v, %v; want the newest fact", scoredIDs(similar), err)
	}
}

// Searches reject a missing query embedding rather than reporting no matches,
// and survive limits near math.MaxInt.
func testQueryEdgeCases(t *testing.T, st store.Store) {
	ctx := context.Background()
	o := newOrg(t, st)
	emb := embedding(t, mainModel, 1, 0, 0, 0)
	insert(t, st, newFact(o, domain.CompanyScope(), "only fact", emb), nil)
	company := []domain.Scope{domain.CompanyScope()}

	var zeroScope domain.Scope
	if _, err := st.ListFacts(ctx, store.ListFilter{CompanyID: o.company.ID, Scope: zeroScope}); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("ListFacts with zero scope: want ErrInvalidInput, got %v", err)
	}
	if _, err := st.Search(ctx, store.SimilarInScopeQuery(o.company.ID, domain.CompanyScope(), domain.Embedding{}, 0, 0)); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("similar search without a query: want ErrInvalidInput, got %v", err)
	}
	if _, err := st.Search(ctx, store.SimilarInScopeQuery(o.company.ID, zeroScope, emb, 0, 0)); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("similar search with zero scope: want ErrInvalidInput, got %v", err)
	}
	if _, err := st.Search(ctx, store.SearchQuery{UnverifiedWeight: 1, CompanyID: o.company.ID, Scopes: company, Weights: domain.DefaultScopeWeights()}); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("Search without a query: want ErrInvalidInput, got %v", err)
	}
	if _, err := st.Search(ctx, store.SearchQuery{UnverifiedWeight: 1, CompanyID: o.company.ID, Scopes: []domain.Scope{zeroScope}, Query: emb, Weights: domain.DefaultScopeWeights()}); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("Search with zero scope: want ErrInvalidInput, got %v", err)
	}
	if res, err := st.Search(ctx, store.SearchQuery{UnverifiedWeight: 1, CompanyID: o.company.ID, Query: emb}); err != nil || res == nil || len(res) != 0 {
		t.Fatalf("Search with no scopes: got %v (nil=%v), %v; want empty non-nil slice", scoredIDs(res), res == nil, err)
	}
	res, err := st.Search(ctx, store.SearchQuery{
		UnverifiedWeight: 1,
		CompanyID:        o.company.ID, Scopes: company, Query: emb, Limit: math.MaxInt/2 + 1, Weights: domain.DefaultScopeWeights(),
	})
	if err != nil || len(res) != 1 {
		t.Fatalf("Search with a huge limit: got %v, %v; want the one fact", scoredIDs(res), err)
	}
}

// A scope's own facts are found even when a broader scope holds many facts
// closer to the query. PostgreSQL's HNSW index covers every scope, so this
// guards ADR-0007 (iterative scan, literal dimension predicate). The search
// repeats past the point where PostgreSQL switches to a generic cached plan.
// NoCrowding runs the crowding check on its own, for adapters that have more
// than one search path and need to run it on each (see ADR-0011).
func NoCrowding(t *testing.T, st store.Store) { testNoCrowding(t, st) }

func testNoCrowding(t *testing.T, st store.Store) {
	ctx := context.Background()
	o := newOrg(t, st)
	team := domain.TeamScope(o.teams[0].ID)
	query := embedding(t, mainModel, 1, 0, 0, 0)

	for i := range 120 {
		insert(t, st, newFact(o, domain.CompanyScope(), fmt.Sprintf("company fact %d", i), query), nil)
	}
	teamEmb := embedding(t, mainModel, 0.8, 0.6, 0, 0) // similarity 0.8 to the query
	for i := range 2 {
		insert(t, st, newFact(o, team, fmt.Sprintf("team fact %d", i), teamEmb), nil)
	}

	for iter := range 10 {
		res, err := st.Search(ctx, store.SearchQuery{
			UnverifiedWeight: 1,
			CompanyID:        o.company.ID, Scopes: []domain.Scope{team}, Query: query,
			MinSimilarity: 0.5, Limit: 5, Weights: domain.DefaultScopeWeights(),
		})
		if err != nil || len(res) != 2 {
			t.Fatalf("iteration %d: team search got %d results (%v), want the 2 team facts", iter, len(res), err)
		}
	}

	// With company weighted down to 0.75, the team facts (0.8 * 1.0) outrank exact company matches (1.0 * 0.75).
	weights := domain.ScopeWeights{Team: 1, Unit: 0.9, Function: 0.85, Company: 0.75}
	res, err := st.Search(ctx, store.SearchQuery{
		UnverifiedWeight: 1,
		CompanyID:        o.company.ID, Scopes: []domain.Scope{team, domain.CompanyScope()}, Query: query,
		MinSimilarity: 0.5, Limit: 5, Weights: weights,
	})
	if err != nil || len(res) != 5 || res[0].Fact.Scope != team || res[1].Fact.Scope != team {
		t.Fatalf("cascade: got %v, %v; want the 2 team facts first", scoredIDs(res), err)
	}
}

func ids(facts []domain.Fact) []string {
	out := make([]string, len(facts))
	for i, f := range facts {
		out[i] = f.Content
	}
	return out
}

func scoredIDs(res []domain.ScoredFact) []string {
	out := make([]string, len(res))
	for i, r := range res {
		out[i] = fmt.Sprintf("%s(%.4f)", r.Fact.Content, r.FinalScore)
	}
	return out
}
