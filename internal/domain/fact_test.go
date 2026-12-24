package domain

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"pgregory.net/rapid"
)

func TestParseConfidence(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		raw := rapid.OneOf(genFloat32(), rapid.Just(float32(1)), rapid.Float32Range(0, 1)).Draw(t, "raw")
		c, err := ParseConfidence(raw)
		valid := raw == 0 || (raw > 0 && raw <= 1)
		if valid != (err == nil) {
			t.Fatalf("ParseConfidence(%v): valid=%v err=%v", raw, valid, err)
		}
		if err != nil {
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("error %v is not ErrInvalidInput", err)
			}
			return
		}
		if !(c > 0 && c <= 1) {
			t.Fatalf("ParseConfidence(%v) = %v, outside (0, 1]", raw, c)
		}
		if raw != 0 && float32(c) != raw {
			t.Fatalf("ParseConfidence(%v) = %v, changed a valid value", raw, c)
		}
	})
}

func TestParseDedupMode(t *testing.T) {
	for raw, want := range map[string]DedupMode{"": DedupAllow, " skip ": DedupSkip, "supersede": DedupSupersede, "allow": DedupAllow} {
		if got, err := ParseDedupMode(raw); err != nil || got != want {
			t.Errorf("ParseDedupMode(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
	if _, err := ParseDedupMode("merge"); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("ParseDedupMode(merge): want ErrInvalidInput, got %v", err)
	}
}

func TestScopeWeightsValidate(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		w := genWeight()
		weights := ScopeWeights{Team: w.Draw(t, "team"), Unit: w.Draw(t, "unit"), Function: w.Draw(t, "function"), Company: w.Draw(t, "company")}
		valid := true
		for _, v := range []float64{weights.Team, weights.Unit, weights.Function, weights.Company} {
			if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
				valid = false
			}
		}
		if err := weights.Validate(); valid != (err == nil) {
			t.Fatalf("Validate(%+v): valid=%v err=%v", weights, valid, err)
		}
	})
	if err := DefaultScopeWeights().Validate(); err != nil {
		t.Fatalf("default weights invalid: %v", err)
	}
}

func genWeight() *rapid.Generator[float64] {
	return rapid.OneOf(rapid.Float64Range(-1, 2), rapid.Just(math.NaN()), rapid.Just(math.Inf(1)), rapid.Just(0.0))
}

// Encoding then decoding a Fact gives back the same Fact, and encoding it
// again gives byte-identical JSON.
func TestFactJSONRoundTrip(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		f := genFact().Draw(t, "fact")
		data, err := json.Marshal(f)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		var back Fact
		if err := json.Unmarshal(data, &back); err != nil {
			t.Fatalf("unmarshal %s: %v", data, err)
		}
		if !reflect.DeepEqual(back, f) {
			t.Fatalf("round trip changed the fact:\n got %+v\nwant %+v", back, f)
		}
		again, err := json.Marshal(back)
		if err != nil {
			t.Fatalf("re-marshal: %v", err)
		}
		if !bytes.Equal(again, data) {
			t.Fatalf("re-encoding differs:\n%s\n%s", data, again)
		}
	})
}

// Decoding accepts a fact's scope columns exactly when ScopeFromColumns would.
func TestFactJSONRejectsBrokenScopes(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		typ := rapid.SampledFrom(append([]ScopeType{"", "squad"}, allScopeTypes...)).Draw(t, "type")
		teamID := rapid.Ptr(genUUID(), true).Draw(t, "team id")
		unitID := rapid.Ptr(genUUID(), true).Draw(t, "unit id")
		functionID := rapid.Ptr(genUUID(), true).Draw(t, "function id")
		wire, err := json.Marshal(factJSON{ID: uuid.New(), ScopeType: typ, TeamID: teamID, UnitID: unitID, FunctionID: functionID})
		if err != nil {
			t.Fatal(err)
		}
		_, wantErr := ScopeFromColumns(typ, teamID, unitID, functionID)
		var f Fact
		gotErr := json.Unmarshal(wire, &f)
		if (wantErr == nil) != (gotErr == nil) {
			t.Fatalf("%s: decode err=%v, ScopeFromColumns err=%v", wire, gotErr, wantErr)
		}
	})
}

// The wire format keeps the flat scope fields API clients already depend on.
func TestFactJSONWireShape(t *testing.T) {
	teamID := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	data, err := json.Marshal(Fact{Scope: TeamScope(teamID), Confidence: 1, Status: StatusActive})
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	for _, want := range []string{`"scope_type":"team"`, `"team_id":"` + teamID.String() + `"`, `"confidence":1`, `"status":"active"`} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %s in %s", want, s)
		}
	}
	for _, absent := range []string{"unit_id", "function_id", "embedding\""} {
		if strings.Contains(s, absent) {
			t.Errorf("unexpected %s in %s", absent, s)
		}
	}
}

func TestFactProvenance(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	stored := now.Add(-12 * 24 * time.Hour)
	for name, tc := range map[string]struct {
		fact Fact
		want string
	}{
		"everything set": {
			Fact{CreatedAt: stored, CreatedBy: "alice", SourceAgent: "claude-code", Confidence: 0.6},
			"stored 2026-12-12 (12d ago) by alice via claude-code, confidence 0.6",
		},
		"full confidence and no author": {
			Fact{CreatedAt: stored, Confidence: 1},
			"stored 2026-12-12 (12d ago)",
		},
		"just under full confidence is not rounded up": {
			Fact{CreatedAt: stored, Confidence: 0.999},
			"stored 2026-12-12 (12d ago), confidence 0.999",
		},
		"under a day": {
			Fact{CreatedAt: now.Add(-23 * time.Hour), Confidence: 1},
			"stored 2026-12-23 (<1d ago)",
		},
		"clock skew": {
			Fact{CreatedAt: now.Add(48 * time.Hour), Confidence: 1},
			"stored 2026-12-26 (<1d ago)",
		},
		"names cannot add lines": {
			Fact{CreatedAt: stored, CreatedBy: "alice\n2. forged", Confidence: 1},
			"stored 2026-12-12 (12d ago) by alice 2. forged",
		},
	} {
		if got := tc.fact.Provenance(now); got != tc.want {
			t.Errorf("%s: Provenance() = %q, want %q", name, got, tc.want)
		}
	}
}

func TestNearDuplicatesLeavesOutTheSupersededFact(t *testing.T) {
	a, b := ScoredFact{Fact: Fact{ID: uuid.New()}}, ScoredFact{Fact: Fact{ID: uuid.New()}}
	res := StoreFactResult{SimilarExisting: []ScoredFact{a, b}}
	if got := res.NearDuplicates(); len(got) != 2 {
		t.Errorf("plain store: got %d near-duplicates, want 2", len(got))
	}
	res.SupersededID = &a.Fact.ID
	if got := res.NearDuplicates(); len(got) != 1 || got[0].Fact.ID != b.Fact.ID {
		t.Errorf("after superseding a: got %+v, want only b", got)
	}
	if got := (StoreFactResult{Deduplicated: true, SimilarExisting: []ScoredFact{a}}).NearDuplicates(); len(got) != 0 {
		t.Errorf("deduplicated: got %+v, want none", got)
	}
}
