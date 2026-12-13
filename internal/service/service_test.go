package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/embedder"
	"github.com/vss96/punk-records/internal/store/memory"
)

func setupTestService(t failer) *Service {
	t.Helper()
	ctx := context.Background()
	svc := New(memory.New(), embedder.NewLocalHash(256))

	if _, err := svc.UpsertCompany(ctx, "acme", "Acme Corp"); err != nil {
		t.Fatalf("UpsertCompany: %v", err)
	}
	if _, err := svc.UpsertUnit(ctx, "acme", "payments", "Payments"); err != nil {
		t.Fatalf("UpsertUnit payments: %v", err)
	}
	if _, err := svc.UpsertUnit(ctx, "acme", "growth", "Growth"); err != nil {
		t.Fatalf("UpsertUnit growth: %v", err)
	}
	if _, err := svc.UpsertTeam(ctx, "acme", "payments", "checkout", "Checkout"); err != nil {
		t.Fatalf("UpsertTeam checkout: %v", err)
	}
	if _, err := svc.UpsertTeam(ctx, "acme", "payments", "ledger", "Ledger"); err != nil {
		t.Fatalf("UpsertTeam ledger: %v", err)
	}
	if _, err := svc.UpsertTeam(ctx, "acme", "growth", "onboarding", "Onboarding"); err != nil {
		t.Fatalf("UpsertTeam onboarding: %v", err)
	}
	if _, err := svc.UpsertFunction(ctx, "acme", "engineering", "Engineering"); err != nil {
		t.Fatalf("UpsertFunction engineering: %v", err)
	}
	if _, err := svc.UpsertFunction(ctx, "acme", "product", "Product"); err != nil {
		t.Fatalf("UpsertFunction product: %v", err)
	}
	return svc
}

func TestMatrixHierarchyAndTeamIsolation(t *testing.T) {
	ctx := context.Background()
	svc := setupTestService(t)

	// Session 1 in checkout (payments unit, engineering function) stores facts across scopes.
	checkoutEng := domain.CallerContext{
		CompanySlug:  "acme",
		TeamSlug:     "checkout",
		FunctionSlug: "engineering",
		SessionID:    "session-1",
		User:         "alice",
	}

	if _, err := svc.StoreFact(ctx, domain.StoreFactInput{
		Context:   checkoutEng,
		ScopeType: domain.ScopeTeam,
		Content:   "Checkout Redis cluster runs on port 6380 with TLS required",
		Tags:      []string{"redis"},
	}); err != nil {
		t.Fatalf("store team fact: %v", err)
	}
	if _, err := svc.StoreFact(ctx, domain.StoreFactInput{
		Context:   checkoutEng,
		ScopeType: domain.ScopeUnit,
		Content:   "Payments unit uses idempotency-key header for all Redis-backed mutations",
		Tags:      []string{"redis"},
	}); err != nil {
		t.Fatalf("store unit fact: %v", err)
	}
	if _, err := svc.StoreFact(ctx, domain.StoreFactInput{
		Context:   checkoutEng,
		ScopeType: domain.ScopeFunction,
		Content:   "Engineering standard requires Redis clients to set read timeout <= 2s",
		Tags:      []string{"redis"},
	}); err != nil {
		t.Fatalf("store function fact: %v", err)
	}
	if _, err := svc.StoreFact(ctx, domain.StoreFactInput{
		Context:   checkoutEng,
		ScopeType: domain.ScopeCompany,
		Content:   "Acme security policy forbids unencrypted Redis traffic",
		Tags:      []string{"redis"},
	}); err != nil {
		t.Fatalf("store company fact: %v", err)
	}

	// Sibling team (ledger) in the same unit stores a team-private fact.
	if _, err := svc.StoreFact(ctx, domain.StoreFactInput{
		Context: domain.CallerContext{
			CompanySlug:  "acme",
			TeamSlug:     "ledger",
			FunctionSlug: "engineering",
			SessionID:    "session-2",
		},
		ScopeType: domain.ScopeTeam,
		Content:   "Ledger Redis cluster uses DB index 4 exclusively",
		Tags:      []string{"redis"},
	}); err != nil {
		t.Fatalf("store ledger fact: %v", err)
	}

	// Cross-unit engineering team (onboarding in growth unit) searches for Redis engineering rules.
	// Should see engineering function + company facts, NOT checkout/ledger team or payments unit facts.
	onboardingEng := domain.CallerContext{
		CompanySlug:  "acme",
		TeamSlug:     "onboarding",
		FunctionSlug: "engineering",
	}
	minSim := 0.05
	onboardingRes, err := svc.SearchFacts(ctx, domain.SearchFactsInput{
		Context:       onboardingEng,
		Query:         "Redis timeout security policy",
		MinSimilarity: &minSim,
	})
	if err != nil {
		t.Fatalf("search onboarding: %v", err)
	}
	if len(onboardingRes) != 2 {
		t.Fatalf("expected 2 results (function + company), got %d: %+v", len(onboardingRes), onboardingRes)
	}
	for _, r := range onboardingRes {
		if r.Fact.Scope.Type() == domain.ScopeTeam || r.Fact.Scope.Type() == domain.ScopeUnit {
			t.Fatalf("unexpected leakage of %s fact (%s) into onboarding search", r.Fact.Scope.Type(), r.Fact.Content)
		}
	}

	// Session 3 in checkout searches without specifying unit (unit should auto-resolve from team).
	checkoutRes, err := svc.SearchFacts(ctx, domain.SearchFactsInput{
		Context:       checkoutEng,
		Query:         "Redis cluster configuration",
		MinSimilarity: &minSim,
	})
	if err != nil {
		t.Fatalf("search checkout: %v", err)
	}
	if len(checkoutRes) != 4 {
		t.Fatalf("expected 4 results for checkout (team, unit, function, company), got %d", len(checkoutRes))
	}
	for _, r := range checkoutRes {
		if r.Fact.ScopeSlug == "ledger" {
			t.Fatalf("ledger fact leaked into checkout search")
		}
	}

	// Team-only search returns strictly checkout's team fact.
	teamOnlyRes, err := svc.SearchFacts(ctx, domain.SearchFactsInput{
		Context:       checkoutEng,
		Query:         "Redis",
		TeamOnly:      true,
		MinSimilarity: &minSim,
	})
	if err != nil {
		t.Fatalf("search team_only: %v", err)
	}
	if len(teamOnlyRes) != 1 || teamOnlyRes[0].Fact.Scope.Type() != domain.ScopeTeam || teamOnlyRes[0].Fact.ScopeSlug != "checkout" {
		t.Fatalf("expected only checkout team fact, got %+v", teamOnlyRes)
	}
}

func TestWeightedCascadeOrderingAndHighRelevanceOverride(t *testing.T) {
	ctx := context.Background()
	svc := setupTestService(t)

	caller := domain.CallerContext{
		CompanySlug:  "acme",
		TeamSlug:     "checkout",
		FunctionSlug: "engineering",
	}

	// Store identical content across all 4 scopes to verify exact tie-breaking weights:
	// team (1.0) > unit (0.9) > function (0.85) > company (0.78).
	identical := "deploy pipeline uses blue green canary rollouts"
	for _, sc := range []domain.ScopeType{domain.ScopeCompany, domain.ScopeFunction, domain.ScopeUnit, domain.ScopeTeam} {
		if _, err := svc.StoreFact(ctx, domain.StoreFactInput{
			Context:   caller,
			ScopeType: sc,
			Content:   identical,
		}); err != nil {
			t.Fatalf("store %s: %v", sc, err)
		}
	}

	minSim := 0.1
	res, err := svc.SearchFacts(ctx, domain.SearchFactsInput{
		Context:       caller,
		Query:         identical,
		MinSimilarity: &minSim,
	})
	if err != nil {
		t.Fatalf("SearchFacts: %v", err)
	}
	if len(res) != 4 {
		t.Fatalf("expected 4 results, got %d", len(res))
	}
	wantOrder := []domain.ScopeType{domain.ScopeTeam, domain.ScopeUnit, domain.ScopeFunction, domain.ScopeCompany}
	for i, want := range wantOrder {
		if res[i].Fact.Scope.Type() != want {
			t.Fatalf("rank %d: got %s, want %s (scores: %+v)", i, res[i].Fact.Scope.Type(), want, res)
		}
	}

	// Now verify a highly relevant company fact outranks a weakly relevant team fact.
	if _, err := svc.StoreFact(ctx, domain.StoreFactInput{
		Context:   caller,
		ScopeType: domain.ScopeTeam,
		Content:   "checkout uses blue button styling on mobile receipts",
	}); err != nil {
		t.Fatalf("store weak team fact: %v", err)
	}
	if _, err := svc.StoreFact(ctx, domain.StoreFactInput{
		Context:   caller,
		ScopeType: domain.ScopeCompany,
		Content:   "quarterly incident postmortem template lives in notion",
	}); err != nil {
		t.Fatalf("store strong company fact: %v", err)
	}

	res2, err := svc.SearchFacts(ctx, domain.SearchFactsInput{
		Context:       caller,
		Query:         "quarterly incident postmortem template notion",
		MinSimilarity: &minSim,
	})
	if err != nil {
		t.Fatalf("SearchFacts 2: %v", err)
	}
	if len(res2) == 0 || res2[0].Fact.Scope.Type() != domain.ScopeCompany {
		t.Fatalf("expected company fact to rank first for exact match, got %+v", res2)
	}
}

func TestDedupSupersedeArchiveAndTTL(t *testing.T) {
	ctx := context.Background()
	svc := setupTestService(t)

	caller := domain.CallerContext{
		CompanySlug: "acme",
		TeamSlug:    "checkout",
		SessionID:   "s1",
	}

	r1, err := svc.StoreFact(ctx, domain.StoreFactInput{
		Context: caller,
		Content: "Checkout service rate limit is 100 requests per second",
	})
	if err != nil {
		t.Fatalf("store r1: %v", err)
	}

	// DedupSkip returns existing fact without inserting a duplicate.
	rSkip, err := svc.StoreFact(ctx, domain.StoreFactInput{
		Context:   caller,
		Content:   "Checkout service rate limit is 100 requests per second",
		DedupMode: domain.DedupSkip,
	})
	if err != nil {
		t.Fatalf("store rSkip: %v", err)
	}
	if !rSkip.Deduplicated || rSkip.Fact.ID != r1.Fact.ID {
		t.Fatalf("expected deduplicated match to %s, got %+v", r1.Fact.ID, rSkip)
	}

	// DedupSupersede inserts new fact and marks old fact superseded.
	rSup, err := svc.StoreFact(ctx, domain.StoreFactInput{
		Context:   caller,
		Content:   "Checkout service rate limit is 100 requests per second (updated)",
		DedupMode: domain.DedupSupersede,
	})
	if err != nil {
		t.Fatalf("store rSup: %v", err)
	}
	if rSup.SupersededID == nil || *rSup.SupersededID != r1.Fact.ID {
		t.Fatalf("expected SupersededID=%s, got %v", r1.Fact.ID, rSup.SupersededID)
	}
	oldFact, err := svc.GetFact(ctx, caller, r1.Fact.ID)
	if err != nil {
		t.Fatalf("GetFact old: %v", err)
	}
	if oldFact.Status != domain.StatusSuperseded || oldFact.SupersededBy == nil || *oldFact.SupersededBy != rSup.Fact.ID {
		t.Fatalf("expected old fact to be superseded by %s, got %+v", rSup.Fact.ID, oldFact)
	}

	// Archive removes from active search.
	if err := svc.ArchiveFact(ctx, caller, rSup.Fact.ID); err != nil {
		t.Fatalf("ArchiveFact: %v", err)
	}
	minSim := 0.05
	res, err := svc.SearchFacts(ctx, domain.SearchFactsInput{
		Context:       caller,
		Query:         "rate limit",
		MinSimilarity: &minSim,
	})
	if err != nil {
		t.Fatalf("SearchFacts after archive: %v", err)
	}
	if len(res) != 0 {
		t.Fatalf("expected 0 active results after archive, got %d", len(res))
	}

	// Unit mismatch validation.
	_, err = svc.ResolveContext(ctx, domain.CallerContext{
		CompanySlug: "acme",
		TeamSlug:    "checkout",
		UnitSlug:    "growth",
	})
	if !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for mismatched team/unit, got %v", err)
	}

	// Verify TTL validation rejects <= 0.
	zeroTTL := 0
	_, err = svc.StoreFact(ctx, domain.StoreFactInput{
		Context:  caller,
		Content:  "ephemeral fact",
		TTLHours: &zeroTTL,
	})
	if !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for ttl_hours=0, got %v", err)
	}

	// Store a valid TTL fact and ensure it's active.
	ttl := 1
	rTTL, err := svc.StoreFact(ctx, domain.StoreFactInput{
		Context:  caller,
		Content:  "temporary maintenance window tonight",
		TTLHours: &ttl,
	})
	if err != nil {
		t.Fatalf("store valid TTL: %v", err)
	}
	if rTTL.Fact.ExpiresAt == nil || !rTTL.Fact.ExpiresAt.After(time.Now().UTC()) {
		t.Fatalf("expected future ExpiresAt, got %v", rTTL.Fact.ExpiresAt)
	}
}

// A fact's UUID gives no access outside its company: another company gets
// ErrNotFound, exactly as for a missing fact, and the fact stays active.
func TestFactAccessIsCompanyScoped(t *testing.T) {
	ctx := context.Background()
	svc := setupTestService(t)
	if _, err := svc.UpsertCompany(ctx, "globex", "Globex"); err != nil {
		t.Fatalf("UpsertCompany globex: %v", err)
	}
	acme := domain.CallerContext{CompanySlug: "acme", TeamSlug: "checkout"}
	globex := domain.CallerContext{CompanySlug: "globex"}
	stored, err := svc.StoreFact(ctx, domain.StoreFactInput{Context: acme, Content: "acme internal secret"})
	if err != nil {
		t.Fatalf("StoreFact: %v", err)
	}
	id := stored.Fact.ID

	if _, err := svc.GetFact(ctx, globex, id); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetFact from another company: want ErrNotFound, got %v", err)
	}
	if err := svc.ArchiveFact(ctx, globex, id); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("ArchiveFact from another company: want ErrNotFound, got %v", err)
	}
	for _, noCompany := range []domain.CallerContext{{}, {CompanySlug: "  ", TeamSlug: "checkout"}} {
		if _, err := svc.GetFact(ctx, noCompany, id); !errors.Is(err, domain.ErrInvalidInput) {
			t.Fatalf("GetFact with no company: want ErrInvalidInput, got %v", err)
		}
		if err := svc.ArchiveFact(ctx, noCompany, id); !errors.Is(err, domain.ErrInvalidInput) {
			t.Fatalf("ArchiveFact with no company: want ErrInvalidInput, got %v", err)
		}
	}

	// The owning team still sees it active.
	got, err := svc.GetFact(ctx, acme, id)
	if err != nil || got.Status != domain.StatusActive {
		t.Fatalf("GetFact from owner: got %+v, %v; want active", got, err)
	}
	if err := svc.ArchiveFact(ctx, acme, id); err != nil {
		t.Fatalf("ArchiveFact from owner: %v", err)
	}
}

// With no scope_type, ListFacts lists only the caller's team (ADR-0001): never
// a sibling team's facts, and it needs a team rather than listing everything.
func TestListFactsDefaultsToCallerTeam(t *testing.T) {
	ctx := context.Background()
	svc := setupTestService(t)
	checkout := domain.CallerContext{CompanySlug: "acme", TeamSlug: "checkout"}
	ledger := domain.CallerContext{CompanySlug: "acme", TeamSlug: "ledger"}
	mine, err := svc.StoreFact(ctx, domain.StoreFactInput{Context: checkout, Content: "checkout deploys on tuesdays"})
	if err != nil {
		t.Fatalf("StoreFact checkout: %v", err)
	}
	if _, err := svc.StoreFact(ctx, domain.StoreFactInput{Context: ledger, Content: "ledger closes books at midnight"}); err != nil {
		t.Fatalf("StoreFact ledger: %v", err)
	}
	if _, err := svc.StoreFact(ctx, domain.StoreFactInput{Context: checkout, ScopeType: domain.ScopeCompany, Content: "acme uses go"}); err != nil {
		t.Fatalf("StoreFact company: %v", err)
	}

	listed, err := svc.ListFacts(ctx, domain.ListFactsInput{Context: checkout})
	if err != nil || len(listed) != 1 || listed[0].ID != mine.Fact.ID {
		t.Fatalf("ListFacts with no scope: got %v, %v; want only checkout's own fact", listed, err)
	}
	if _, err := svc.ListFacts(ctx, domain.ListFactsInput{Context: domain.CallerContext{CompanySlug: "acme"}}); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("ListFacts with no scope and no team: want ErrInvalidInput, got %v", err)
	}
	company, err := svc.ListFacts(ctx, domain.ListFactsInput{Context: domain.CallerContext{CompanySlug: "acme"}, ScopeType: domain.ScopeCompany})
	if err != nil || len(company) != 1 {
		t.Fatalf("ListFacts company scope: got %v, %v; want the one company fact", company, err)
	}
}

// Get, archive, and supersede by ID reach only facts on the caller's path
// (ADR-0011): a sibling team's or another function's fact is ErrNotFound,
// like a missing one, and is left unchanged.
func TestFactAccessByIDIsPathScoped(t *testing.T) {
	ctx := context.Background()
	svc := setupTestService(t)
	checkoutEng := domain.CallerContext{CompanySlug: "acme", TeamSlug: "checkout", FunctionSlug: "engineering"}
	ledgerProduct := domain.CallerContext{CompanySlug: "acme", TeamSlug: "ledger", FunctionSlug: "product"}
	store := func(caller domain.CallerContext, scope domain.ScopeType, content string) domain.Fact {
		t.Helper()
		res, err := svc.StoreFact(ctx, domain.StoreFactInput{Context: caller, ScopeType: scope, Content: content})
		if err != nil {
			t.Fatalf("StoreFact %q: %v", content, err)
		}
		return res.Fact
	}
	ledgerFact := store(ledgerProduct, domain.ScopeTeam, "ledger closes books at midnight")
	productFact := store(ledgerProduct, domain.ScopeFunction, "product reviews specs on fridays")
	unitFact := store(ledgerProduct, domain.ScopeUnit, "payments on-call rotates weekly")
	companyFact := store(ledgerProduct, domain.ScopeCompany, "acme ships from main")

	for _, off := range []domain.Fact{ledgerFact, productFact} {
		if _, err := svc.GetFact(ctx, checkoutEng, off.ID); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("GetFact of off-path %s fact: want ErrNotFound, got %v", off.Scope.Type(), err)
		}
		if err := svc.ArchiveFact(ctx, checkoutEng, off.ID); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("ArchiveFact of off-path %s fact: want ErrNotFound, got %v", off.Scope.Type(), err)
		}
		id := off.ID
		if _, err := svc.StoreFact(ctx, domain.StoreFactInput{Context: checkoutEng, Content: "takeover " + off.Content, SupersedesFactID: &id}); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("superseding off-path %s fact: want ErrNotFound, got %v", off.Scope.Type(), err)
		}
		if got, err := svc.GetFact(ctx, ledgerProduct, off.ID); err != nil || got.Status != domain.StatusActive {
			t.Errorf("off-path %s fact after foreign attempts: got %+v, %v; want active", off.Scope.Type(), got, err)
		}
	}
	// A caller naming only the company reaches only company-wide facts.
	if _, err := svc.GetFact(ctx, domain.CallerContext{CompanySlug: "acme"}, ledgerFact.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("GetFact of a team fact with company-only context: want ErrNotFound, got %v", err)
	}
	// Facts on the caller's path stay reachable: the shared unit and the company.
	for _, on := range []domain.Fact{unitFact, companyFact} {
		if _, err := svc.GetFact(ctx, checkoutEng, on.ID); err != nil {
			t.Errorf("GetFact of on-path %s fact: %v", on.Scope.Type(), err)
		}
	}
	if err := svc.ArchiveFact(ctx, checkoutEng, unitFact.ID); err != nil {
		t.Errorf("ArchiveFact of the caller's unit fact: %v", err)
	}
}
