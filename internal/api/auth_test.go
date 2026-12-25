package api

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/embedder"
	"github.com/vss96/punk-records/internal/service"
	"github.com/vss96/punk-records/internal/store/memory"
)

const rootKey = "root key" // PUNK_API_KEY may hold a space

// newKeyedServer returns a server with one company, and a way to get a client
// for any key.
func newKeyedServer(t *testing.T, apiKey string) (root *Client, clientFor func(secret string) *Client) {
	t.Helper()
	ctx := context.Background()
	svc := service.New(memory.New(), embedder.NewLocalHash(256))
	httpCli := newHandlerHTTPClient(NewServer(svc, apiKey, nil).Handler())
	clientFor = func(secret string) *Client { return NewClient("http://punkd.local", secret, httpCli) }
	root = clientFor(apiKey)
	_, err := root.UpsertCompany(ctx, "acme", "Acme")
	if err == nil {
		_, err = root.UpsertUnit(ctx, "acme", "payments", "Payments")
	}
	for _, team := range []string{"checkout", "refunds"} {
		if err == nil {
			_, err = root.UpsertTeam(ctx, "acme", "payments", team, team)
		}
	}
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	return root, clientFor
}

func TestNamedKeysOverHTTP(t *testing.T) {
	ctx := context.Background()
	root, clientFor := newKeyedServer(t, rootKey)
	created, err := root.CreateKey(ctx, domain.CreateKeyInput{Name: "checkout-agents", Role: "member", CompanySlug: "acme", TeamSlug: "checkout"})
	if err != nil {
		t.Fatalf("CreateKey: %v", err)
	}
	member := clientFor(created.Secret)

	// No context at all: the key says which company and team this is.
	res, err := member.StoreFact(ctx, domain.StoreFactInput{Content: "Checkout deploys on Tuesdays"})
	if err != nil || res.Fact.ScopeSlug != "checkout" || res.Fact.CreatedByKey != "checkout-agents" {
		t.Fatalf("StoreFact: got %+v, %v", res, err)
	}
	refunds := domain.CallerContext{TeamSlug: "refunds"}
	if _, err := member.SearchFacts(ctx, domain.SearchFactsInput{Context: refunds, Query: "deploys"}); err != nil {
		t.Errorf("reading as a sibling team: %v", err)
	}
	if _, err := member.StoreFact(ctx, domain.StoreFactInput{Context: refunds, Content: "x"}); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("writing as a sibling team: want ErrForbidden, got %v", err)
	}
	if _, err := member.ListKeys(ctx); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("member listing keys: want ErrForbidden, got %v", err)
	}

	if keys, err := root.ListKeys(ctx); err != nil || len(keys) != 1 || keys[0].TeamSlug != "checkout" || keys[0].RevokedAt != nil {
		t.Errorf("ListKeys: got %+v, %v", keys, err)
	}
	if k, err := root.RevokeKey(ctx, "checkout-agents"); err != nil || k.RevokedAt == nil {
		t.Fatalf("RevokeKey: got %+v, %v", k, err)
	}
	if _, err := member.ListCompanies(ctx); !errors.Is(err, domain.ErrUnauthorized) {
		t.Errorf("revoked key: want ErrUnauthorized, got %v", err)
	}
	if _, err := clientFor(domain.NewSecret()).ListCompanies(ctx); !errors.Is(err, domain.ErrUnauthorized) {
		t.Errorf("unknown key: want ErrUnauthorized, got %v", err)
	}
	if _, err := root.RevokeKey(ctx, "nobody"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("revoking an unknown key: want ErrNotFound, got %v", err)
	}
}

func TestKeysNeedAuthenticationTurnedOn(t *testing.T) {
	root, _ := newKeyedServer(t, "")
	_, err := root.CreateKey(context.Background(), domain.CreateKeyInput{Name: "k", Role: "admin"})
	if !errors.Is(err, domain.ErrConflict) {
		t.Errorf("CreateKey without PUNK_API_KEY: want ErrConflict, got %v", err)
	}
}

func TestReviewOverHTTP(t *testing.T) {
	ctx := context.Background()
	root, clientFor := newKeyedServer(t, rootKey)
	newClient := func(name, role string) *Client {
		created, err := root.CreateKey(ctx, domain.CreateKeyInput{Name: name, Role: role, CompanySlug: "acme", TeamSlug: "checkout"})
		if err != nil {
			t.Fatalf("CreateKey: %v", err)
		}
		return clientFor(created.Secret)
	}
	member, lead := newClient("agents", "member"), newClient("lead", "maintainer")
	var facts []domain.Fact
	for _, content := range []string{"Deploys freeze in December", "Every service logs JSON"} {
		res, err := member.StoreFact(ctx, domain.StoreFactInput{ScopeType: domain.ScopeCompany, Content: content})
		if err != nil || res.Fact.Status != domain.StatusProposed {
			t.Fatalf("StoreFact: got %+v, %v", res, err)
		}
		facts = append(facts, res.Fact)
	}

	if got, err := member.ListProposals(ctx, domain.ListProposalsInput{Limit: 1, Offset: 1}); err != nil || len(got) != 1 || got[0].ID != facts[1].ID {
		t.Errorf("second page: got %+v, %v", got, err)
	}
	if _, err := member.ApproveFact(ctx, domain.CallerContext{}, facts[0].ID); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("approving with a member key: want ErrForbidden, got %v", err)
	}
	if f, err := lead.ApproveFact(ctx, domain.CallerContext{}, facts[0].ID); err != nil || f.Status != domain.StatusActive || f.ReviewedByKey != "lead" {
		t.Errorf("ApproveFact: got %+v, %v", f, err)
	}
	// PUNK_API_KEY has no name, and has to say which company it means.
	if _, err := root.RejectFact(ctx, domain.CallerContext{}, facts[1].ID); !errors.Is(err, domain.ErrInvalidInput) {
		t.Errorf("RejectFact without a company: want ErrInvalidInput, got %v", err)
	}
	if f, err := root.RejectFact(ctx, domain.CallerContext{CompanySlug: "acme"}, facts[1].ID); err != nil || f.Status != domain.StatusArchived || f.ReviewedAt == nil || f.ReviewedByKey != "" {
		t.Errorf("RejectFact: got %+v, %v", f, err)
	}
	if _, err := lead.RejectFact(ctx, domain.CallerContext{}, facts[1].ID); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("rejecting it again: want ErrConflict, got %v", err)
	}
}

// A handler wired up without requireAuth gets a service that refuses everything.
func TestUnauthenticatedContextMayDoNothing(t *testing.T) {
	svc := service.New(memory.New(), embedder.NewLocalHash(256))
	s := NewServer(svc, rootKey, nil)
	r, err := http.NewRequest(http.MethodGet, "/", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.as(r).ListCompanies(r.Context()); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("want ErrForbidden, got %v", err)
	}
}
