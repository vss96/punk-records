package domain

import (
	"errors"
	"testing"

	"pgregory.net/rapid"
)

func genCallerContext() *rapid.Generator[CallerContext] {
	// Small alphabet so overlapping and empty values are common.
	field := rapid.StringMatching(`[ab]{0,2}`)
	return rapid.Custom(func(t *rapid.T) CallerContext {
		return CallerContext{
			CompanySlug:  field.Draw(t, "company"),
			TeamSlug:     field.Draw(t, "team"),
			UnitSlug:     field.Draw(t, "unit"),
			FunctionSlug: field.Draw(t, "function"),
			User:         field.Draw(t, "user"),
			SessionID:    field.Draw(t, "session"),
			Agent:        field.Draw(t, "agent"),
		}
	})
}

func TestCallerContextMerge(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := genCallerContext().Draw(t, "a")
		b := genCallerContext().Draw(t, "b")
		c := genCallerContext().Draw(t, "c")
		var empty CallerContext

		if got := a.Merge(empty); got != a {
			t.Fatalf("merging nothing changed %+v into %+v", a, got)
		}
		if got := empty.Merge(a); got != a {
			t.Fatalf("merging onto nothing gave %+v, want %+v", got, a)
		}
		if once, twice := a.Merge(b), a.Merge(b).Merge(b); once != twice {
			t.Fatalf("not idempotent: %+v vs %+v", once, twice)
		}
		if l, r := a.Merge(b).Merge(c), a.Merge(b.Merge(c)); l != r {
			t.Fatalf("not associative: %+v vs %+v", l, r)
		}

		// Every non-empty override field wins; every empty one keeps the base value.
		m := a.Merge(b)
		pairs := [][3]string{
			{a.CompanySlug, b.CompanySlug, m.CompanySlug},
			{a.TeamSlug, b.TeamSlug, m.TeamSlug},
			{a.UnitSlug, b.UnitSlug, m.UnitSlug},
			{a.FunctionSlug, b.FunctionSlug, m.FunctionSlug},
			{a.User, b.User, m.User},
			{a.SessionID, b.SessionID, m.SessionID},
			{a.Agent, b.Agent, m.Agent},
		}
		for _, p := range pairs {
			base, override, got := p[0], p[1], p[2]
			want := base
			if override != "" {
				want = override
			}
			if got != want {
				t.Fatalf("field merge(%q, %q) = %q, want %q", base, override, got, want)
			}
		}
	})
}

func genResolvedContext() *rapid.Generator[ResolvedContext] {
	ref := rapid.Custom(func(t *rapid.T) OrgRef {
		return OrgRef{ID: genUUID().Draw(t, "id"), Slug: rapid.StringMatching(`[a-z]{1,4}`).Draw(t, "slug")}
	})
	return rapid.Custom(func(t *rapid.T) ResolvedContext {
		return ResolvedContext{
			CompanyID:   genUUID().Draw(t, "company id"),
			CompanySlug: "acme",
			Team:        rapid.Ptr(ref, true).Draw(t, "team"),
			Unit:        rapid.Ptr(ref, true).Draw(t, "unit"),
			Function:    rapid.Ptr(ref, true).Draw(t, "function"),
		}
	})
}

// Scope(t) succeeds exactly when the caller's context includes level t, and
// names that level's entity. Path lists those scopes nearest first and always
// ends with company.
func TestResolvedContextScopesAndPath(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		r := genResolvedContext().Draw(t, "resolved")
		refs := map[ScopeType]*OrgRef{ScopeTeam: r.Team, ScopeUnit: r.Unit, ScopeFunction: r.Function}

		var want []Scope
		for _, typ := range allScopeTypes {
			s, err := r.Scope(typ)
			ref := refs[typ]
			present := typ == ScopeCompany || ref != nil
			if present != (err == nil) {
				t.Fatalf("Scope(%s): present=%v err=%v", typ, present, err)
			}
			if err != nil {
				if !errors.Is(err, ErrInvalidInput) {
					t.Fatalf("Scope(%s) error %v is not ErrInvalidInput", typ, err)
				}
				continue
			}
			if s.Type() != typ {
				t.Fatalf("Scope(%s) has type %s", typ, s.Type())
			}
			if id, ok := s.EntityID(); ok && id != ref.ID {
				t.Fatalf("Scope(%s) names %s, want %s", typ, id, ref.ID)
			}
			want = append(want, s)
		}

		path := r.Path()
		if len(path) != len(want) {
			t.Fatalf("Path() = %v, want %v", path, want)
		}
		for i := range want {
			if path[i] != want[i] {
				t.Fatalf("Path()[%d] = %s, want %s", i, path[i], want[i])
			}
		}
		if last := path[len(path)-1]; last != CompanyScope() {
			t.Fatalf("Path() ends with %s, want company", last)
		}
	})

	if _, err := (ResolvedContext{}).Scope("squad"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("unknown scope type: want ErrInvalidInput, got %v", err)
	}
}
