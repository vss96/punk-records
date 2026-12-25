package service

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/vss96/punk-records/internal/domain"
)

// asKey creates a key and returns the service as its holder, the way a request
// that carries it is served.
func asKey(t *testing.T, svc *Service, name string, role domain.Role, company, team string) *Service {
	t.Helper()
	ctx := context.Background()
	created, err := svc.CreateKey(ctx, domain.CreateKeyInput{Name: name, Role: string(role), CompanySlug: company, TeamSlug: team})
	if err != nil {
		t.Fatalf("CreateKey %s: %v", name, err)
	}
	p, err := svc.Authenticate(ctx, created.Secret)
	if err != nil {
		t.Fatalf("Authenticate %s: %v", name, err)
	}
	return svc.As(p)
}

// TestRolesLimitChanges is ADR-0021's table: what each role may do to a fact in
// each scope, for keys of the checkout team.
func TestRolesLimitChanges(t *testing.T) {
	ctx := context.Background()
	svc := setupTestService(t)
	member := asKey(t, svc, "member", domain.RoleMember, "acme", "checkout")
	maintainer := asKey(t, svc, "maintainer", domain.RoleMaintainer, "acme", "checkout")
	admin := asKey(t, svc, "admin", domain.RoleAdmin, "", "")

	type may struct{ change, verify bool }
	for _, tc := range []struct {
		scope              string
		scopeType          domain.ScopeType
		caller             domain.CallerContext
		member, maintainer may
	}{
		{"own team", domain.ScopeTeam, domain.CallerContext{TeamSlug: "checkout"}, may{true, true}, may{true, true}},
		{"sibling team", domain.ScopeTeam, domain.CallerContext{TeamSlug: "ledger"}, may{}, may{}},
		{"own unit", domain.ScopeUnit, domain.CallerContext{TeamSlug: "checkout"}, may{false, true}, may{true, true}},
		{"another unit", domain.ScopeUnit, domain.CallerContext{UnitSlug: "growth"}, may{false, true}, may{true, true}},
		{"function", domain.ScopeFunction, domain.CallerContext{TeamSlug: "checkout", FunctionSlug: "engineering"}, may{false, true}, may{true, true}},
		{"company", domain.ScopeCompany, domain.CallerContext{TeamSlug: "checkout"}, may{false, true}, may{true, true}},
	} {
		for _, who := range []struct {
			name string
			svc  *Service
			may  may
		}{{"member", member, tc.member}, {"maintainer", maintainer, tc.maintainer}, {"admin", admin, may{true, true}}} {
			t.Run(who.name+"/"+tc.scope, func(t *testing.T) {
				caller := tc.caller
				caller.CompanySlug = "acme"
				store := func(s *Service, content string, supersedes *uuid.UUID) (*domain.StoreFactResult, error) {
					return s.StoreFact(ctx, domain.StoreFactInput{Context: caller, ScopeType: tc.scopeType, Content: content, SupersedesFactID: supersedes})
				}
				check := func(op string, allowed bool, err error) {
					t.Helper()
					if allowed && err != nil {
						t.Errorf("%s: %v", op, err)
					}
					if !allowed && !errors.Is(err, domain.ErrForbidden) {
						t.Errorf("%s: want ErrForbidden, got %v", op, err)
					}
				}
				// A member's fact for more than one team is only a proposal.
				proposes := who.name == "member" && tc.scopeType != domain.ScopeTeam
				checkStore := func(op string, res *domain.StoreFactResult, err error) {
					t.Helper()
					check(op, who.may.change || proposes, err)
					if err == nil && (res.Fact.Status == domain.StatusProposed) != proposes {
						t.Errorf("%s: got status %s", op, res.Fact.Status)
					}
				}
				var ids []uuid.UUID
				for range 3 {
					res, err := store(svc, "seeded by the operator", nil)
					if err != nil {
						t.Fatalf("seed: %v", err)
					}
					ids = append(ids, res.Fact.ID)
				}

				_, err := who.svc.GetFact(ctx, caller, ids[0])
				check("get", true, err)
				_, err = who.svc.ListFacts(ctx, domain.ListFactsInput{Context: caller, ScopeType: tc.scopeType})
				check("list", true, err)
				_, err = who.svc.SearchFacts(ctx, domain.SearchFactsInput{Context: caller, Query: "seeded", Scopes: []domain.ScopeType{tc.scopeType}})
				check("search", true, err)

				_, err = who.svc.VerifyFact(ctx, ids[0], domain.VerifyFactInput{Context: caller})
				check("verify", who.may.verify, err)
				res, err := store(who.svc, "added", nil)
				checkStore("store", res, err)
				res, err = store(who.svc, "replacement", &ids[1])
				checkStore("supersede", res, err)
				check("archive", who.may.change, who.svc.ArchiveFact(ctx, caller, ids[2]))

				for i, retired := range map[int]domain.FactStatus{0: domain.StatusActive, 1: domain.StatusSuperseded, 2: domain.StatusArchived} {
					want := domain.StatusActive
					if who.may.change {
						want = retired
					}
					if f, err := svc.GetFact(ctx, caller, ids[i]); err != nil || f.Status != want {
						t.Errorf("fact %d afterwards: got %+v, %v; want status %s", i, f, err, want)
					}
				}
			})
		}
	}
}

func TestOnlyAdminsManageOrgAndKeys(t *testing.T) {
	ctx := context.Background()
	svc := setupTestService(t)
	for _, role := range []domain.Role{domain.RoleMember, domain.RoleMaintainer} {
		s := asKey(t, svc, string(role), role, "acme", "checkout")
		errs := map[string]error{}
		_, errs["company"] = s.UpsertCompany(ctx, "acme", "Renamed")
		_, errs["unit"] = s.UpsertUnit(ctx, "acme", "u", "U")
		_, errs["team"] = s.UpsertTeam(ctx, "acme", "growth", "checkout", "Moved")
		_, errs["function"] = s.UpsertFunction(ctx, "acme", "f", "F")
		_, errs["create key"] = s.CreateKey(ctx, domain.CreateKeyInput{Name: "x", Role: "admin"})
		_, errs["list keys"] = s.ListKeys(ctx)
		_, errs["revoke key"] = s.RevokeKey(ctx, string(role))
		for op, err := range errs {
			if !errors.Is(err, domain.ErrForbidden) {
				t.Errorf("%s as %s: want ErrForbidden, got %v", op, role, err)
			}
		}
	}
}

// A key works in its own company only, whatever the request names, and another
// company's existence doesn't show.
func TestKeysStayInTheirCompany(t *testing.T) {
	ctx := context.Background()
	svc := setupTestService(t)
	if _, err := svc.UpsertCompany(ctx, "globex", "Globex"); err != nil {
		t.Fatal(err)
	}
	res, err := svc.StoreFact(ctx, domain.StoreFactInput{Context: domain.CallerContext{CompanySlug: "globex"}, ScopeType: domain.ScopeCompany, Content: "globex only"})
	if err != nil {
		t.Fatal(err)
	}
	s := asKey(t, svc, "acme-key", domain.RoleMaintainer, "acme", "checkout")

	for _, company := range []string{"globex", "no-such-company"} {
		caller := domain.CallerContext{CompanySlug: company}
		errs := map[string]error{}
		_, errs["store"] = s.StoreFact(ctx, domain.StoreFactInput{Context: caller, ScopeType: domain.ScopeCompany, Content: "x"})
		_, errs["search"] = s.SearchFacts(ctx, domain.SearchFactsInput{Context: caller, Query: "x"})
		_, errs["list"] = s.ListFacts(ctx, domain.ListFactsInput{Context: caller, ScopeType: domain.ScopeCompany})
		_, errs["get"] = s.GetFact(ctx, caller, res.Fact.ID)
		errs["archive"] = s.ArchiveFact(ctx, caller, res.Fact.ID)
		_, errs["verify"] = s.VerifyFact(ctx, res.Fact.ID, domain.VerifyFactInput{Context: caller})
		_, errs["org"] = s.GetOrgHierarchy(ctx, company)
		_, errs["units"] = s.ListUnits(ctx, company)
		_, errs["teams"] = s.ListTeams(ctx, company)
		_, errs["functions"] = s.ListFunctions(ctx, company)
		for op, err := range errs {
			if !errors.Is(err, domain.ErrForbidden) {
				t.Errorf("%s in %s: want ErrForbidden, got %v", op, company, err)
			}
		}
	}
	// By ID alone, the fact is missing like any other company's.
	if _, err := s.GetFact(ctx, domain.CallerContext{}, res.Fact.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("get by ID: want ErrNotFound, got %v", err)
	}
	if cos, err := s.ListCompanies(ctx); err != nil || len(cos) != 1 || cos[0].Slug != "acme" {
		t.Errorf("ListCompanies: got %+v, %v; want acme alone", cos, err)
	}
}

// The key supplies the company and team, and its name is recorded next to the
// user the caller claims to be.
func TestKeyIdentifiesTheCaller(t *testing.T) {
	ctx := context.Background()
	svc := setupTestService(t)
	s := asKey(t, svc, "checkout-agents", domain.RoleMember, "acme", "checkout")
	res, err := s.StoreFact(ctx, domain.StoreFactInput{Context: domain.CallerContext{User: "someone-else"}, Content: "Checkout deploys on Tuesdays"})
	if err != nil {
		t.Fatal(err)
	}
	if f := res.Fact; f.ScopeSlug != "checkout" || f.CreatedByKey != "checkout-agents" || f.CreatedBy != "someone-else" {
		t.Errorf("got scope %q, key %q, user %q", f.ScopeSlug, f.CreatedByKey, f.CreatedBy)
	}
	open, err := svc.StoreFact(ctx, domain.StoreFactInput{Context: domain.CallerContext{CompanySlug: "acme", TeamSlug: "checkout"}, Content: "No key here"})
	if err != nil || open.Fact.CreatedByKey != "" {
		t.Errorf("without a key: got %q, %v", open.Fact.CreatedByKey, err)
	}
}

func TestCreateKeyInputAndRevocation(t *testing.T) {
	ctx := context.Background()
	svc := setupTestService(t)
	for name, in := range map[string]domain.CreateKeyInput{
		"bad name":             {Name: "Not OK", Role: "member", CompanySlug: "acme", TeamSlug: "checkout"},
		"no role":              {Name: "k", CompanySlug: "acme", TeamSlug: "checkout"},
		"unknown role":         {Name: "k", Role: "owner", CompanySlug: "acme", TeamSlug: "checkout"},
		"member without team":  {Name: "k", Role: "member", CompanySlug: "acme"},
		"admin with a company": {Name: "k", Role: "admin", CompanySlug: "acme"},
	} {
		if _, err := svc.CreateKey(ctx, in); !errors.Is(err, domain.ErrInvalidInput) {
			t.Errorf("%s: want ErrInvalidInput, got %v", name, err)
		}
	}

	created, err := svc.CreateKey(ctx, domain.CreateKeyInput{Name: "short-lived", Role: "member", CompanySlug: "acme", TeamSlug: "checkout"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RevokeKey(ctx, "short-lived"); err != nil {
		t.Fatal(err)
	}
	for name, secret := range map[string]string{"revoked": created.Secret, "unknown": domain.NewSecret(), "empty": ""} {
		if _, err := svc.Authenticate(ctx, secret); !errors.Is(err, domain.ErrUnauthorized) {
			t.Errorf("%s key: want ErrUnauthorized, got %v", name, err)
		}
	}
}
