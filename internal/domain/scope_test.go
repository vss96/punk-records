package domain

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"pgregory.net/rapid"
)

// A Scope survives a trip through its stored column form unchanged, and that
// form sets exactly the one column its type calls for.
func TestScopeColumnsRoundTrip(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := genScope().Draw(t, "scope")
		teamID, unitID, functionID := s.Columns()

		set := 0
		for _, p := range []*uuid.UUID{teamID, unitID, functionID} {
			if p != nil {
				set++
			}
		}
		_, hasEntity := s.EntityID()
		if (set == 1) != hasEntity || set > 1 {
			t.Fatalf("%s: %d columns set, entity scope=%v", s, set, hasEntity)
		}

		back, err := ScopeFromColumns(s.Type(), teamID, unitID, functionID)
		if err != nil {
			t.Fatalf("ScopeFromColumns(%s columns): %v", s, err)
		}
		if back != s {
			t.Fatalf("round trip: got %s, want %s", back, s)
		}
	})
}

// ScopeFromColumns accepts a column combination exactly when it follows the
// single-scope rule (the chk_fact_scope_columns constraint), and otherwise
// reports ErrInvalidInput.
func TestScopeFromColumnsAcceptsExactlySingleScope(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		typ := rapid.SampledFrom(append([]ScopeType{"", "team ", "squad"}, allScopeTypes...)).Draw(t, "type")
		teamID := rapid.Ptr(genUUID(), true).Draw(t, "team id")
		unitID := rapid.Ptr(genUUID(), true).Draw(t, "unit id")
		functionID := rapid.Ptr(genUUID(), true).Draw(t, "function id")

		var want *uuid.UUID // the column that must be the only one set
		switch typ {
		case ScopeTeam:
			want = teamID
		case ScopeUnit:
			want = unitID
		case ScopeFunction:
			want = functionID
		}
		others := 0
		for _, p := range []*uuid.UUID{teamID, unitID, functionID} {
			if p != nil && p != want {
				others++
			}
		}
		valid := typ.Valid() && others == 0 && (typ == ScopeCompany) == (want == nil)

		s, err := ScopeFromColumns(typ, teamID, unitID, functionID)
		if valid != (err == nil) {
			t.Fatalf("type %q team=%v unit=%v function=%v: valid=%v but err=%v", typ, teamID, unitID, functionID, valid, err)
		}
		if err != nil {
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("error %v is not ErrInvalidInput", err)
			}
			return
		}
		if s.Type() != typ {
			t.Fatalf("type: got %s, want %s", s.Type(), typ)
		}
		if id, ok := s.EntityID(); ok && id != *want {
			t.Fatalf("entity id: got %s, want %s", id, *want)
		}
	})
}

func TestParseScopeType(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		pad := rapid.StringMatching(`[ \t]{0,2}`)
		valid := rapid.SampledFrom(allScopeTypes).Draw(t, "valid")
		raw := pad.Draw(t, "left") + string(valid) + pad.Draw(t, "right")
		got, err := ParseScopeType(raw)
		if err != nil || got != valid {
			t.Fatalf("ParseScopeType(%q) = %q, %v; want %q", raw, got, err, valid)
		}

		junk := rapid.String().Filter(func(s string) bool {
			return !ScopeType(strings.TrimSpace(s)).Valid()
		}).Draw(t, "junk")
		if _, err := ParseScopeType(junk); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("ParseScopeType(%q): want ErrInvalidInput, got %v", junk, err)
		}
	})
}

func TestZeroScopeIsInvalid(t *testing.T) {
	var zero Scope
	if !zero.IsZero() {
		t.Fatal("zero Scope should report IsZero")
	}
	if _, ok := zero.EntityID(); ok {
		t.Fatal("zero Scope should have no entity ID")
	}
	if CompanyScope().IsZero() {
		t.Fatal("company scope is not the zero Scope")
	}
}
