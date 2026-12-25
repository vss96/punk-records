package service

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/vss96/punk-records/internal/domain"
)

func TestProposedFactWaitsForAMaintainer(t *testing.T) {
	ctx := context.Background()
	svc := setupTestService(t)
	member := asKey(t, svc, "agents", domain.RoleMember, "acme", "checkout")
	lead := asKey(t, svc, "growth-lead", domain.RoleMaintainer, "acme", "onboarding")
	propose := func(content string, supersedes *uuid.UUID) *domain.StoreFactResult {
		t.Helper()
		res, err := member.StoreFact(ctx, domain.StoreFactInput{ScopeType: domain.ScopeCompany, Content: content, SupersedesFactID: supersedes})
		if err != nil {
			t.Fatalf("propose %q: %v", content, err)
		}
		if res.Fact.Status != domain.StatusProposed || res.SupersededID != nil {
			t.Fatalf("propose %q: got %+v", content, res)
		}
		return res
	}
	// found is what the company's agents see: a search and a listing must agree.
	found := func(content string) bool {
		t.Helper()
		in := domain.CallerContext{CompanySlug: "acme", TeamSlug: "ledger"}
		results, err := svc.SearchFacts(ctx, domain.SearchFactsInput{Context: in, Query: content})
		if err != nil {
			t.Fatal(err)
		}
		listed, err := svc.ListFacts(ctx, domain.ListFactsInput{Context: in, ScopeType: domain.ScopeCompany})
		if err != nil {
			t.Fatal(err)
		}
		inSearch, inList := false, false
		for _, r := range results {
			inSearch = inSearch || r.Fact.Content == content
		}
		for _, f := range listed {
			inList = inList || f.Content == content
		}
		if inSearch != inList {
			t.Fatalf("%q: in search %v, in list %v", content, inSearch, inList)
		}
		return inSearch
	}

	old, err := svc.StoreFact(ctx, domain.StoreFactInput{Context: domain.CallerContext{CompanySlug: "acme"}, ScopeType: domain.ScopeCompany, Content: "Releases happen on Mondays"})
	if err != nil {
		t.Fatal(err)
	}
	const content = "Production deploys freeze in the last week of December"
	first := propose(content, &old.Fact.ID)
	if again := propose(content, &old.Fact.ID); !again.Deduplicated || again.Fact.ID != first.Fact.ID {
		t.Errorf("proposing it again: got %+v; want the one that waits", again)
	}
	stale := propose("Nobody deploys on public holidays", &old.Fact.ID)
	if other := propose(content, nil); other.Deduplicated {
		t.Error("the same text that replaces nothing is another proposal")
	} else if f, err := lead.RejectFact(ctx, domain.CallerContext{}, other.Fact.ID); err != nil || f.Status != domain.StatusArchived || f.ReviewedByKey != "growth-lead" || f.ReviewedAt == nil {
		t.Errorf("reject: got %+v, %v", f, err)
	}
	if found(content) || !found("Releases happen on Mondays") {
		t.Error("a proposal is already published")
	}

	// Its author can read it, but not decide on it, nor can anyone archive or verify it.
	waiting, err := member.ListProposals(ctx, domain.ListProposalsInput{})
	if err != nil || len(waiting) != 2 || waiting[0].ID != first.Fact.ID {
		t.Fatalf("ListProposals: got %+v, %v", waiting, err)
	}
	for name, decide := range map[string]func(context.Context, domain.CallerContext, uuid.UUID) (*domain.Fact, error){"approve": member.ApproveFact, "reject": member.RejectFact} {
		if _, err := decide(ctx, domain.CallerContext{}, first.Fact.ID); !errors.Is(err, domain.ErrForbidden) {
			t.Errorf("%s with a member key: want ErrForbidden, got %v", name, err)
		}
	}
	if err := lead.ArchiveFact(ctx, domain.CallerContext{}, first.Fact.ID); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("archive a proposal: want ErrConflict, got %v", err)
	}
	if _, err := lead.VerifyFact(ctx, first.Fact.ID, domain.VerifyFactInput{}); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("verify a proposal: want ErrConflict, got %v", err)
	}

	approved, err := lead.ApproveFact(ctx, domain.CallerContext{}, first.Fact.ID)
	if err != nil || approved.Status != domain.StatusActive || approved.ReviewedByKey != "growth-lead" || approved.CreatedByKey != "agents" {
		t.Fatalf("approve: got %+v, %v", approved, err)
	}
	if !found(content) || found("Releases happen on Mondays") {
		t.Error("approval didn't publish the fact and retire the one it replaces")
	}
	if _, err := lead.RejectFact(ctx, domain.CallerContext{}, first.Fact.ID); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("review it twice: want ErrConflict, got %v", err)
	}
	// The other proposal replaces a fact that is now retired, so it no longer counts.
	if _, err := member.StoreFact(ctx, domain.StoreFactInput{ScopeType: domain.ScopeCompany, Content: stale.Fact.Content, SupersedesFactID: &old.Fact.ID}); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("proposing to replace a retired fact again: want ErrConflict, got %v", err)
	}
	// Once it is active, dedup works as for any fact.
	res, err := member.StoreFact(ctx, domain.StoreFactInput{ScopeType: domain.ScopeCompany, Content: content, DedupMode: domain.DedupSkip})
	if err != nil || !res.Deduplicated || res.Fact.ID != first.Fact.ID {
		t.Errorf("dedup skip: got %+v, %v", res, err)
	}
	if res := propose(content, nil); res.Deduplicated || len(res.NearDuplicates()) != 1 {
		t.Errorf("dedup allow: got %+v", res)
	}
	picked, err := member.StoreFact(ctx, domain.StoreFactInput{ScopeType: domain.ScopeCompany, Content: content, DedupMode: domain.DedupSupersede})
	if err != nil || picked.Fact.Supersedes == nil || *picked.Fact.Supersedes != first.Fact.ID || len(picked.NearDuplicates()) != 0 {
		t.Errorf("dedup supersede: got %+v, %v", picked, err)
	}
}

func TestReviewStaysInTheCompany(t *testing.T) {
	ctx := context.Background()
	svc := setupTestService(t)
	for _, step := range []func() error{
		func() error { _, err := svc.UpsertCompany(ctx, "globex", "Globex"); return err },
		func() error { _, err := svc.UpsertUnit(ctx, "globex", "u", "U"); return err },
		func() error { _, err := svc.UpsertTeam(ctx, "globex", "u", "t", "T"); return err },
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	res, err := asKey(t, svc, "globex-agents", domain.RoleMember, "globex", "t").
		StoreFact(ctx, domain.StoreFactInput{ScopeType: domain.ScopeCompany, Content: "globex only"})
	if err != nil {
		t.Fatal(err)
	}
	lead := asKey(t, svc, "acme-lead", domain.RoleMaintainer, "acme", "checkout")
	if _, err := lead.ApproveFact(ctx, domain.CallerContext{}, res.Fact.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("approve: want ErrNotFound, got %v", err)
	}
	if _, err := lead.ApproveFact(ctx, domain.CallerContext{CompanySlug: "globex"}, res.Fact.ID); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("approve as globex: want ErrForbidden, got %v", err)
	}
	if got, err := lead.ListProposals(ctx, domain.ListProposalsInput{}); err != nil || len(got) != 0 {
		t.Errorf("ListProposals: got %+v, %v", got, err)
	}
	if _, err := lead.ListProposals(ctx, domain.ListProposalsInput{Context: domain.CallerContext{CompanySlug: "globex"}}); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("ListProposals of globex: want ErrForbidden, got %v", err)
	}
}
