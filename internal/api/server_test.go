package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/embedder"
	"github.com/vss96/punk-records/internal/service"
	"github.com/vss96/punk-records/internal/store/memory"
)

// Both the in-process service and the HTTP client must expose the same 14 org and fact operations.
type fullAPI interface {
	UpsertCompany(ctx context.Context, slug, name string) (*domain.Company, error)
	ListCompanies(ctx context.Context) ([]domain.Company, error)
	UpsertUnit(ctx context.Context, companySlug, slug, name string) (*domain.Unit, error)
	ListUnits(ctx context.Context, companySlug string) ([]domain.Unit, error)
	UpsertTeam(ctx context.Context, companySlug, unitSlug, slug, name string) (*domain.Team, error)
	ListTeams(ctx context.Context, companySlug string) ([]domain.Team, error)
	UpsertFunction(ctx context.Context, companySlug, slug, name string) (*domain.Function, error)
	ListFunctions(ctx context.Context, companySlug string) ([]domain.Function, error)
	GetOrgHierarchy(ctx context.Context, companySlug string) (*domain.OrgHierarchy, error)
	StoreFact(ctx context.Context, input domain.StoreFactInput) (*domain.StoreFactResult, error)
	SearchFacts(ctx context.Context, input domain.SearchFactsInput) ([]domain.ScoredFact, error)
	ListFacts(ctx context.Context, input domain.ListFactsInput) ([]domain.Fact, error)
	GetFact(ctx context.Context, caller domain.CallerContext, id uuid.UUID) (*domain.Fact, error)
	ArchiveFact(ctx context.Context, caller domain.CallerContext, id uuid.UUID) error
}

var (
	_ fullAPI = (*service.Service)(nil)
	_ fullAPI = (*Client)(nil)
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func newHandlerHTTPClient(h http.Handler) *http.Client {
	return &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, r)
			return rec.Result(), nil
		}),
	}
}

func TestHTTPAPILifecycleAndAuth(t *testing.T) {
	ctx := context.Background()
	svc := service.New(memory.New(), embedder.NewLocalHash(256))
	srv := NewServer(svc, "secret-token", nil)
	httpCli := newHandlerHTTPClient(srv.Handler())

	// Unauthenticated client fails on /api/v1/*, succeeds on /healthz.
	unauthClient := NewClient("http://punkd.local", "", httpCli)
	if _, err := unauthClient.UpsertCompany(ctx, "acme", "Acme"); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized, got %v", err)
	}
	resp, err := httpCli.Get("http://punkd.local/healthz")
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /healthz status=%d, want 200", resp.StatusCode)
	}

	client := NewClient("http://punkd.local", "secret-token", httpCli)

	if _, err := client.UpsertCompany(ctx, "acme", "Acme Corp"); err != nil {
		t.Fatalf("UpsertCompany: %v", err)
	}
	if _, err := client.UpsertUnit(ctx, "acme", "payments", "Payments"); err != nil {
		t.Fatalf("UpsertUnit: %v", err)
	}
	if _, err := client.UpsertTeam(ctx, "acme", "payments", "checkout", "Checkout"); err != nil {
		t.Fatalf("UpsertTeam: %v", err)
	}
	if _, err := client.UpsertFunction(ctx, "acme", "engineering", "Engineering"); err != nil {
		t.Fatalf("UpsertFunction: %v", err)
	}

	org, err := client.GetOrgHierarchy(ctx, "acme")
	if err != nil {
		t.Fatalf("GetOrgHierarchy: %v", err)
	}
	if len(org.Teams) != 1 || len(org.Units) != 1 || len(org.Functions) != 1 {
		t.Fatalf("unexpected org hierarchy: %+v", org)
	}
	if cos, err := client.ListCompanies(ctx); err != nil || len(cos) != 1 || cos[0].Slug != "acme" {
		t.Fatalf("ListCompanies: %+v, %v", cos, err)
	}
	if units, err := client.ListUnits(ctx, "acme"); err != nil || len(units) != 1 || units[0].Slug != "payments" {
		t.Fatalf("ListUnits: %+v, %v", units, err)
	}
	if teams, err := client.ListTeams(ctx, "acme"); err != nil || len(teams) != 1 || teams[0].Slug != "checkout" {
		t.Fatalf("ListTeams: %+v, %v", teams, err)
	}
	if funcs, err := client.ListFunctions(ctx, "acme"); err != nil || len(funcs) != 1 || funcs[0].Slug != "engineering" {
		t.Fatalf("ListFunctions: %+v, %v", funcs, err)
	}

	caller := domain.CallerContext{
		CompanySlug:  "acme",
		TeamSlug:     "checkout",
		FunctionSlug: "engineering",
		SessionID:    "sess-1",
		User:         "bob",
	}

	storedTeam, err := client.StoreFact(ctx, domain.StoreFactInput{
		Context: caller,
		Content: "Checkout service retries Stripe timeouts 3 times",
		Tags:    []string{"stripe"},
	})
	if err != nil {
		t.Fatalf("StoreFact team: %v", err)
	}
	if _, err := client.StoreFact(ctx, domain.StoreFactInput{
		Context:   caller,
		ScopeType: domain.ScopeCompany,
		Content:   "Acme retries external payment APIs with exponential backoff",
		Tags:      []string{"stripe"},
	}); err != nil {
		t.Fatalf("StoreFact company: %v", err)
	}

	minSim := 0.05
	cascade, err := client.SearchFacts(ctx, domain.SearchFactsInput{
		Context:       caller,
		Query:         "Stripe payment retry policy",
		MinSimilarity: &minSim,
	})
	if err != nil {
		t.Fatalf("SearchFacts cascade: %v", err)
	}
	if len(cascade) != 2 {
		t.Fatalf("expected 2 results in cascade, got %d", len(cascade))
	}

	teamOnly, err := client.SearchFacts(ctx, domain.SearchFactsInput{
		Context:       caller,
		Query:         "Stripe",
		TeamOnly:      true,
		MinSimilarity: &minSim,
	})
	if err != nil {
		t.Fatalf("SearchFacts teamOnly: %v", err)
	}
	if len(teamOnly) != 1 || teamOnly[0].Fact.ID != storedTeam.Fact.ID {
		t.Fatalf("expected only team fact %s, got %+v", storedTeam.Fact.ID, teamOnly)
	}

	listed, err := client.ListFacts(ctx, domain.ListFactsInput{
		Context:   caller,
		ScopeType: domain.ScopeTeam,
	})
	if err != nil {
		t.Fatalf("ListFacts: %v", err)
	}
	if len(listed) != 1 {
		t.Fatalf("expected 1 listed team fact, got %d", len(listed))
	}

	// With no scope_type the listing is the caller's team, not the whole company.
	defaultListed, err := client.ListFacts(ctx, domain.ListFactsInput{Context: caller})
	if err != nil || len(defaultListed) != 1 || defaultListed[0].ID != storedTeam.Fact.ID {
		t.Fatalf("ListFacts with no scope_type: got %v, %v; want only the team fact", defaultListed, err)
	}
	if _, err := client.ListFacts(ctx, domain.ListFactsInput{Context: domain.CallerContext{CompanySlug: "acme"}}); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("ListFacts with no scope_type and no team: want ErrInvalidInput, got %v", err)
	}

	// Fact reads and archives are confined to the caller's company.
	if _, err := client.UpsertCompany(ctx, "globex", "Globex"); err != nil {
		t.Fatalf("UpsertCompany globex: %v", err)
	}
	globex := domain.CallerContext{CompanySlug: "globex"}
	if _, err := client.GetFact(ctx, globex, storedTeam.Fact.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetFact from another company: want ErrNotFound, got %v", err)
	}
	if err := client.ArchiveFact(ctx, globex, storedTeam.Fact.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("ArchiveFact from another company: want ErrNotFound, got %v", err)
	}
	if _, err := client.GetFact(ctx, domain.CallerContext{}, storedTeam.Fact.ID); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("GetFact with no company: want ErrInvalidInput, got %v", err)
	}
	// The X-Punk-Company header names the company too.
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://punkd.local/api/v1/facts/"+storedTeam.Fact.ID.String(), nil)
	req.Header.Set("Authorization", "Bearer secret-token")
	req.Header.Set("X-Punk-Company", "acme")
	resp, err = httpCli.Do(req)
	if err != nil {
		t.Fatalf("GET fact with header: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET fact with X-Punk-Company: status %d, want 200", resp.StatusCode)
	}
	got, err := client.GetFact(ctx, caller, storedTeam.Fact.ID)
	if err != nil || got.Status != domain.StatusActive {
		t.Fatalf("GetFact from owner: got %+v, %v; want active", got, err)
	}

	if err := client.ArchiveFact(ctx, caller, storedTeam.Fact.ID); err != nil {
		t.Fatalf("ArchiveFact: %v", err)
	}
	afterArchive, err := client.ListFacts(ctx, domain.ListFactsInput{
		Context:   caller,
		ScopeType: domain.ScopeTeam,
	})
	if err != nil {
		t.Fatalf("ListFacts after archive: %v", err)
	}
	if len(afterArchive) != 0 {
		t.Fatalf("expected 0 active team facts after archive, got %d", len(afterArchive))
	}
}

// Free-text context fields may hold characters a header cannot (a newline,
// say). Over a real transport, which rejects such headers before sending,
// every fact call must still work, and the body keeps the value intact.
func TestClientSendsContextThatIsNotAValidHeaderValue(t *testing.T) {
	ctx := context.Background()
	svc := service.New(memory.New(), embedder.NewLocalHash(64))
	if _, err := svc.UpsertCompany(ctx, "acme", "Acme"); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(NewServer(svc, "", nil).Handler())
	defer ts.Close()
	client := NewClient(ts.URL, "", ts.Client())

	caller := domain.CallerContext{CompanySlug: "acme", User: "alice\nbob", SessionID: "s\r1", Agent: "claude\ncode"}
	fact, err := client.StoreFact(ctx, domain.StoreFactInput{Context: caller, ScopeType: domain.ScopeCompany, Content: "postgres pool size is 20"})
	if err != nil {
		t.Fatalf("StoreFact: %v", err)
	}
	if fact.Fact.CreatedBy != "alice\nbob" {
		t.Fatalf("CreatedBy = %q, want %q", fact.Fact.CreatedBy, "alice\nbob")
	}
	if _, err := client.SearchFacts(ctx, domain.SearchFactsInput{Context: caller, Query: "postgres pool"}); err != nil {
		t.Fatalf("SearchFacts: %v", err)
	}
	if _, err := client.ListFacts(ctx, domain.ListFactsInput{Context: caller, ScopeType: domain.ScopeCompany}); err != nil {
		t.Fatalf("ListFacts: %v", err)
	}
	if _, err := client.GetFact(ctx, caller, fact.Fact.ID); err != nil {
		t.Fatalf("GetFact: %v", err)
	}
	if err := client.ArchiveFact(ctx, caller, fact.Fact.ID); err != nil {
		t.Fatalf("ArchiveFact: %v", err)
	}
}

func TestClientHealthAndReady(t *testing.T) {
	ctx := context.Background()
	svc := service.New(memory.New(), embedder.NewLocalHash(64))

	readyErr := errors.New("db down")
	var currentErr error
	srv := NewServer(svc, "secret-token", nil, WithReadinessCheck(func(context.Context) error {
		return currentErr
	}))
	handler := srv.Handler()
	httpCli := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			return rec.Result(), nil
		}),
	}

	// Probes work without auth token and report ok when healthy.
	client := NewClient("http://punkd.local", "", httpCli)
	if err := client.Health(ctx); err != nil {
		t.Fatalf("Health() unexpected error: %v", err)
	}
	if err := client.Ready(ctx); err != nil {
		t.Fatalf("Ready() unexpected error: %v", err)
	}

	// Ready fails when dependency probe fails (HTTP 503).
	currentErr = readyErr
	if err := client.Ready(ctx); err == nil {
		t.Fatal("Ready() succeeded when readiness check failed; want error")
	}
}
