package mcpserver_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/vss96/punk-records/internal/api"
	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/embedder"
	"github.com/vss96/punk-records/internal/mcpserver"
	"github.com/vss96/punk-records/internal/service"
	"github.com/vss96/punk-records/internal/store/memory"
)

const rootKey = "root key" // PUNK_API_KEY may hold a space

// bearer sends one key with every request. Changing it mid-session is what a
// caller who got hold of someone else's session ID would do.
type bearer struct{ secret string }

func (b *bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	if b.secret != "" {
		r.Header.Set("Authorization", "Bearer "+b.secret)
	}
	return http.DefaultTransport.RoundTrip(r)
}

func connect(t *testing.T, url string, b *bearer) *mcp.ClientSession {
	t.Helper()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(),
		&mcp.StreamableClientTransport{Endpoint: url + "/mcp", HTTPClient: &http.Client{Transport: b}, DisableStandaloneSSE: true, MaxRetries: -1}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

// newHTTPServer serves a company with two teams. punkd's own default context
// names a different company, which must not leak into a key's session.
func newHTTPServer(t *testing.T, apiKey string) (string, *service.Service) {
	t.Helper()
	ctx := context.Background()
	svc := service.New(memory.New(), embedder.NewLocalHash(256))
	_, err := svc.UpsertCompany(ctx, "acme", "Acme")
	if err == nil {
		_, err = svc.UpsertUnit(ctx, "acme", "payments", "Payments")
	}
	for _, team := range []string{"checkout", "refunds"} {
		if err == nil {
			_, err = svc.UpsertTeam(ctx, "acme", "payments", team, team)
		}
	}
	if err == nil {
		_, err = svc.UpsertCompany(ctx, "globex", "Globex")
	}
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	handler := mcpserver.NewHTTPHandler(svc, domain.CallerContext{CompanySlug: "globex", TeamSlug: "elsewhere", Agent: "default-agent"})
	srv := httptest.NewServer(api.NewServer(svc, apiKey, handler).Handler())
	t.Cleanup(srv.Close)
	return srv.URL, svc
}

func newKey(t *testing.T, svc *service.Service, name, team string) string {
	t.Helper()
	created, err := svc.CreateKey(context.Background(), domain.CreateKeyInput{Name: name, Role: "member", CompanySlug: "acme", TeamSlug: team})
	if err != nil {
		t.Fatalf("CreateKey: %v", err)
	}
	return created.Secret
}

func toolText(t *testing.T, s *mcp.ClientSession, tool string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := s.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	return res.Content[0].(*mcp.TextContent).Text, res.IsError
}

func TestMCPSessionActsForItsKey(t *testing.T) {
	url, svc := newHTTPServer(t, rootKey)
	s := connect(t, url, &bearer{newKey(t, svc, "checkout-agents", "checkout")})

	if text, isErr := toolText(t, s, "store_fact", map[string]any{"content": "Checkout deploys on Tuesdays"}); isErr || !strings.Contains(text, "[team:checkout]") {
		t.Errorf("store_fact: got %q", text)
	}
	text, isErr := toolText(t, s, "search_facts", map[string]any{"query": "Checkout deploys on Tuesdays"})
	if isErr || !strings.Contains(text, "agent=default-agent") || !strings.Contains(text, "key=checkout-agents") {
		t.Errorf("search_facts: got %q", text)
	}
	for name, args := range map[string]map[string]any{
		"another team": {"content": "x", "team": "refunds"},
		"other tenant": {"content": "x", "company": "globex", "scope_type": "company"},
	} {
		if text, isErr := toolText(t, s, "store_fact", args); !isErr || !strings.Contains(text, "forbidden") {
			t.Errorf("%s: got %q, want a forbidden error", name, text)
		}
	}
	company := map[string]any{"content": "Deploys freeze in December", "scope_type": "company"}
	for _, want := range []string{"Proposed fact ", "Not stored: nearly the same fact already waits"} {
		if text, isErr := toolText(t, s, "store_fact", company); isErr || !strings.HasPrefix(text, want) {
			t.Errorf("company fact: got %q, want %q", text, want)
		}
	}
	if text, _ := toolText(t, s, "search_facts", map[string]any{"query": "Deploys freeze in December"}); strings.Contains(text, "freeze") {
		t.Errorf("search_facts returns a proposal: %q", text)
	}
}

// Knowing a session's ID is not enough to use it.
func TestMCPSessionCannotBeTakenOver(t *testing.T) {
	url, svc := newHTTPServer(t, rootKey)
	other := newKey(t, svc, "refunds-agents", "refunds")
	revoked := newKey(t, svc, "gone", "checkout")
	if _, err := svc.RevokeKey(t.Context(), "gone"); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct{ opener, intruder string }{
		"another key on root's session":     {rootKey, other},
		"root key on another key's session": {other, rootKey},
		"revoked key":                       {rootKey, revoked},
	} {
		t.Run(name, func(t *testing.T) {
			b := &bearer{tc.opener}
			s := connect(t, url, b)
			if _, err := s.ListTools(t.Context(), nil); err != nil {
				t.Fatalf("opener: %v", err)
			}
			b.secret = tc.intruder
			if _, err := s.ListTools(t.Context(), nil); err == nil {
				t.Error("the session served a different key")
			}
		})
	}
}

func TestMCPWithoutAuthentication(t *testing.T) {
	url, _ := newHTTPServer(t, "")
	s := connect(t, url, &bearer{})
	if text, isErr := toolText(t, s, "store_fact", map[string]any{"content": "x", "company": "acme", "team": "checkout"}); isErr {
		t.Errorf("store_fact: %s", text)
	}
}

type downEmbedder struct{ embedder.Embedder }

func (downEmbedder) Embed(context.Context, string, embedder.TaskType) (domain.Embedding, error) {
	return domain.Embedding{}, fmt.Errorf("%w: dial tcp 10.0.0.42:11434: connection refused", domain.ErrEmbeddingFailed)
}

func TestHTTPToolErrorsHideServerDetails(t *testing.T) {
	st := memory.New()
	if _, err := st.UpsertCompany(t.Context(), "acme", "Acme"); err != nil {
		t.Fatal(err)
	}
	svc := service.New(st, downEmbedder{embedder.NewLocalHash(8)})
	srv := httptest.NewServer(api.NewServer(svc, "", mcpserver.NewHTTPHandler(svc, domain.CallerContext{CompanySlug: "acme"})).Handler())
	defer srv.Close()
	session := connect(t, srv.URL, &bearer{})

	call := func(args map[string]any) string {
		t.Helper()
		res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "search_facts", Arguments: args})
		if err != nil || !res.IsError || len(res.Content) != 1 {
			t.Fatalf("search_facts(%v) = %+v, %v; want a tool error", args, res, err)
		}
		return res.Content[0].(*mcp.TextContent).Text
	}
	if got := call(map[string]any{"query": "x"}); strings.Contains(got, "10.0.0.42") || !strings.Contains(got, "embedding provider") {
		t.Errorf("embedding failure: got %q, want the provider named without its address", got)
	}
	if got := call(map[string]any{"query": "x", "company": "nowhere"}); !strings.Contains(got, "nowhere") {
		t.Errorf("the caller's own mistake: got %q, want it explained", got)
	}
}

func TestHTTPToolErrorsExplainTheCallersMistake(t *testing.T) {
	st := memory.New()
	if _, err := st.UpsertCompany(t.Context(), "acme", "Acme"); err != nil {
		t.Fatal(err)
	}
	svc := service.New(st, embedder.NewLocalHash(8))
	srv := httptest.NewServer(api.NewServer(svc, "", mcpserver.NewHTTPHandler(svc, domain.CallerContext{CompanySlug: "acme"})).Handler())
	defer srv.Close()
	session := connect(t, srv.URL, &bearer{})

	const id = "0190a5b0-0000-7000-8000-000000000001"
	for name, tc := range map[string]struct {
		tool string
		args map[string]any
		want string
	}{
		"missing argument":   {"search_facts", map[string]any{}, "query"},
		"wrong type":         {"search_facts", map[string]any{"query": 5}, "string"},
		"unknown argument":   {"archive_fact", map[string]any{"id": id, "unexpected": "x"}, "unexpected"},
		"bad superseded ID":  {"store_fact", map[string]any{"content": "x", "supersedes_fact_id": "nope"}, "invalid supersedes_fact_id"},
		"bad ID to get":      {"get_fact", map[string]any{"id": "nope"}, "invalid fact id"},
		"bad ID to archive":  {"archive_fact", map[string]any{"id": "nope"}, "invalid fact id"},
		"bad ID to verify":   {"verify_fact", map[string]any{"id": "nope"}, "invalid fact id"},
		"fact doesn't exist": {"get_fact", map[string]any{"id": id}, "not found"},
	} {
		t.Run(name, func(t *testing.T) {
			res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tc.tool, Arguments: tc.args})
			if err != nil || !res.IsError || len(res.Content) != 1 {
				t.Fatalf("%s(%v) = %+v, %v; want a tool error", tc.tool, tc.args, res, err)
			}
			if got := res.Content[0].(*mcp.TextContent).Text; !strings.Contains(got, tc.want) || strings.Contains(got, "internal server error") {
				t.Errorf("%s(%v): got %q, want it to mention %q", tc.tool, tc.args, got, tc.want)
			}
		})
	}
}
