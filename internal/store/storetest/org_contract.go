package storetest

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/store"
)

// Blank slugs and names are ErrInvalidInput, unknown companies are ErrNotFound,
// and the lists of a company with no children are empty, not nil.
func testOrgInput(t *testing.T, st store.Store) {
	ctx := context.Background()
	co, err := st.UpsertCompany(ctx, "storetest-"+uuid.NewString(), "Empty Co")
	if err != nil {
		t.Fatalf("UpsertCompany: %v", err)
	}
	missing := "storetest-missing-" + uuid.NewString()

	invalid := map[string]error{}
	_, invalid["blank company slug"] = st.UpsertCompany(ctx, "  ", "Name")
	_, invalid["blank company name"] = st.UpsertCompany(ctx, "slug", " ")
	_, invalid["unit without company"] = st.UpsertUnit(ctx, "", "u", "U")
	_, invalid["blank unit slug"] = st.UpsertUnit(ctx, co.Slug, " ", "U")
	_, invalid["blank unit name"] = st.UpsertUnit(ctx, co.Slug, "u", "")
	_, invalid["team without unit"] = st.UpsertTeam(ctx, co.Slug, "", "t", "T")
	_, invalid["blank team slug"] = st.UpsertTeam(ctx, co.Slug, "u", " ", "T")
	_, invalid["blank function slug"] = st.UpsertFunction(ctx, co.Slug, "", "F")
	_, invalid["list units without company"] = st.ListUnits(ctx, "")
	_, invalid["list teams without company"] = st.ListTeams(ctx, " ")
	_, invalid["list functions without company"] = st.ListFunctions(ctx, "")
	_, invalid["hierarchy without company"] = st.GetOrgHierarchy(ctx, "")
	_, invalid["context without company"] = st.ResolveContext(ctx, domain.CallerContext{TeamSlug: "t"})
	_, invalid["nul in company slug"] = st.UpsertCompany(ctx, "acme\x00", "Name")
	_, invalid["nul in company name"] = st.UpsertCompany(ctx, "acme-nul", "Na\x00me")
	_, invalid["nul in unit slug"] = st.UpsertUnit(ctx, co.Slug, "u\x00", "U")
	_, invalid["nul in team slug"] = st.UpsertTeam(ctx, co.Slug, "u", "t\x00", "T")
	_, invalid["nul in function slug"] = st.UpsertFunction(ctx, co.Slug, "f\x00", "F")
	_, invalid["nul in list units company"] = st.ListUnits(ctx, "co\x00")
	for name, err := range invalid {
		if !errors.Is(err, domain.ErrInvalidInput) {
			t.Errorf("%s: want ErrInvalidInput, got %v", name, err)
		}
	}

	notFound := map[string]error{}
	_, notFound["function in unknown company"] = st.UpsertFunction(ctx, missing, "f", "F")
	_, notFound["team in unknown company"] = st.UpsertTeam(ctx, missing, "u", "t", "T")
	_, notFound["team under unknown unit"] = st.UpsertTeam(ctx, co.Slug, "no-such-unit", "t", "T")
	_, notFound["list units of unknown company"] = st.ListUnits(ctx, missing)
	_, notFound["list teams of unknown company"] = st.ListTeams(ctx, missing)
	_, notFound["list functions of unknown company"] = st.ListFunctions(ctx, missing)
	_, notFound["hierarchy of unknown company"] = st.GetOrgHierarchy(ctx, missing)
	_, notFound["context of unknown company"] = st.ResolveContext(ctx, domain.CallerContext{CompanySlug: missing})
	for name, err := range notFound {
		if !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("%s: want ErrNotFound, got %v", name, err)
		}
	}

	// Slugs are trimmed, so padded input names the same entity.
	padded, err := st.UpsertUnit(ctx, "  "+co.Slug+" ", " payments ", "Payments")
	if err != nil || padded.Slug != "payments" {
		t.Fatalf("UpsertUnit with padded slugs: got %+v, %v", padded, err)
	}

	fresh, err := st.UpsertCompany(ctx, "storetest-"+uuid.NewString(), "Fresh Co")
	if err != nil {
		t.Fatalf("UpsertCompany: %v", err)
	}
	units, uErr := st.ListUnits(ctx, fresh.Slug)
	teams, tErr := st.ListTeams(ctx, fresh.Slug)
	funcs, fErr := st.ListFunctions(ctx, fresh.Slug)
	h, hErr := st.GetOrgHierarchy(ctx, fresh.Slug)
	if uErr != nil || tErr != nil || fErr != nil || hErr != nil {
		t.Fatalf("lists of an empty company: %v %v %v %v", uErr, tErr, fErr, hErr)
	}
	if units == nil || teams == nil || funcs == nil || h.Units == nil || h.Teams == nil || h.Functions == nil {
		t.Errorf("lists of an empty company must not be nil: %v %v %v %+v", units, teams, funcs, h)
	}
}

// ResolveContext turns slugs into IDs: a team brings its unit, a unit that
// disagrees with the team's is rejected, and anything unknown is ErrNotFound.
func testResolveContext(t *testing.T, st store.Store) {
	ctx := context.Background()
	o := newOrg(t, st)
	caller := func(team, unit, function string) domain.CallerContext {
		return domain.CallerContext{CompanySlug: "  " + o.company.Slug + " ", TeamSlug: team, UnitSlug: unit, FunctionSlug: function}
	}

	res, err := st.ResolveContext(ctx, caller("", "", ""))
	if err != nil || res.CompanyID != o.company.ID || res.CompanySlug != o.company.Slug || res.Team != nil || res.Unit != nil || res.Function != nil {
		t.Fatalf("company only: got %+v, %v", res, err)
	}

	res, err = st.ResolveContext(ctx, caller(" checkout ", "", "engineering"))
	if err != nil {
		t.Fatalf("team and function: %v", err)
	}
	if res.Team == nil || *res.Team != (domain.OrgRef{ID: o.teams[0].ID, Slug: "checkout"}) ||
		res.Unit == nil || *res.Unit != (domain.OrgRef{ID: o.units[0].ID, Slug: "payments"}) ||
		res.Function == nil || *res.Function != (domain.OrgRef{ID: o.functions[0].ID, Slug: "engineering"}) {
		t.Fatalf("team (with its unit) and function: got %+v", res)
	}

	if _, err := st.ResolveContext(ctx, caller("checkout", "payments", "")); err != nil {
		t.Fatalf("team with its own unit: %v", err)
	}
	res, err = st.ResolveContext(ctx, caller("", "growth", ""))
	if err != nil || res.Team != nil || res.Unit == nil || res.Unit.ID != o.units[1].ID {
		t.Fatalf("unit only: got %+v, %v", res, err)
	}

	if _, err := st.ResolveContext(ctx, caller("checkout", "growth", "")); !errors.Is(err, domain.ErrInvalidInput) {
		t.Errorf("team in another unit: want ErrInvalidInput, got %v", err)
	}
	for name, c := range map[string]domain.CallerContext{
		"nul in optional team":              caller("checkout\x00", "", ""),
		"nul in optional unit":              caller("", "payments\x00", ""),
		"nul in optional unit with team":    caller("checkout", "payments\x00", ""),
		"nul in optional function":          caller("", "", "engineering\x00"),
		"nul in required company of caller": {CompanySlug: o.company.Slug + "\x00"},
	} {
		if _, err := st.ResolveContext(ctx, c); !errors.Is(err, domain.ErrInvalidInput) {
			t.Errorf("%s: want ErrInvalidInput, got %v", name, err)
		}
	}
	for name, c := range map[string]domain.CallerContext{
		"unknown team":     caller("no-such-team", "", ""),
		"unknown unit":     caller("", "no-such-unit", ""),
		"unknown function": caller("", "", "no-such-function"),
	} {
		if _, err := st.ResolveContext(ctx, c); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("%s: want ErrNotFound, got %v", name, err)
		}
	}

	// Another company's entities do not resolve here.
	other := newOrg(t, st)
	if _, err := st.UpsertUnit(ctx, other.company.Slug, "only-in-other", "Only in other"); err != nil {
		t.Fatalf("UpsertUnit: %v", err)
	}
	if _, err := st.ResolveContext(ctx, domain.CallerContext{CompanySlug: o.company.Slug, UnitSlug: "only-in-other"}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("another company's unit: want ErrNotFound, got %v", err)
	}
}
