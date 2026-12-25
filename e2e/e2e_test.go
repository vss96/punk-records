//go:build e2e

// Package e2e drives the real punkd and punk-mcp binaries the way agents and
// operators do: REST to seed the org, the stdio MCP adapter for one agent, the
// Streamable HTTP /mcp endpoint for another, and SIGTERM to stop the daemon.
//
// Run with `make test-e2e`. It always runs against the in-memory store; set
// TEST_DATABASE_URL to also run the same scenario against PostgreSQL.
package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/vss96/punk-records/internal/api"
	"github.com/vss96/punk-records/internal/domain"
)

const apiKey = "e2e-secret"

// PUNK_E2E_PUNKD_BIN and PUNK_E2E_PUNK_MCP_BIN let callers (such as Please)
// supply prebuilt binaries instead of compiling them via `go build`. When
// running via `go test ./e2e/...`, pass absolute paths because Go executes
// tests with CWD set to `e2e/`.
var (
	punkdBin   string
	punkMCPBin string
)

func TestMain(m *testing.M) {
	punkdBin = strings.TrimSpace(os.Getenv("PUNK_E2E_PUNKD_BIN"))
	punkMCPBin = strings.TrimSpace(os.Getenv("PUNK_E2E_PUNK_MCP_BIN"))

	var tmpDir string
	fail := func(format string, args ...any) {
		fmt.Fprintf(os.Stderr, format+"\n", args...)
		if tmpDir != "" {
			_ = os.RemoveAll(tmpDir)
		}
		os.Exit(1)
	}

	if punkdBin == "" || punkMCPBin == "" {
		dir, err := os.MkdirTemp("", "punk-e2e-bin-")
		if err != nil {
			fail("%v", err)
		}
		tmpDir = dir
		for _, spec := range []struct {
			name string
			dst  *string
		}{
			{"punkd", &punkdBin},
			{"punk-mcp", &punkMCPBin},
		} {
			if *spec.dst != "" {
				continue
			}
			outPath := filepath.Join(dir, spec.name)
			build := exec.Command("go", "build", "-o", outPath, "./cmd/"+spec.name)
			build.Dir = ".."
			if out, err := build.CombinedOutput(); err != nil {
				fail("build %s: %v\n%s", spec.name, err, out)
			}
			*spec.dst = outPath
		}
	}

	var err error
	if punkdBin, err = filepath.Abs(punkdBin); err != nil {
		fail("%v", err)
	}
	if punkMCPBin, err = filepath.Abs(punkMCPBin); err != nil {
		fail("%v", err)
	}

	code := m.Run()
	if tmpDir != "" {
		_ = os.RemoveAll(tmpDir)
	}
	os.Exit(code)
}

func TestAgentsShareFactsAcrossTransports(t *testing.T) {
	backends := map[string][]string{"memory": {"PUNK_STORAGE=memory"}}
	if dbURL := os.Getenv("TEST_DATABASE_URL"); dbURL != "" {
		backends["postgres"] = []string{"PUNK_STORAGE=postgres", "DATABASE_URL=" + dbURL}
	} else {
		t.Log("TEST_DATABASE_URL not set; running against the memory store only")
	}
	for name, env := range backends {
		t.Run(name, func(t *testing.T) { runScenario(t, env) })
	}
}

func runScenario(t *testing.T, storageEnv []string) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	baseURL := startPunkd(t, storageEnv)

	// Operators seed the org over REST; the API key is enforced.
	if _, err := api.NewClient(baseURL, "", nil).UpsertCompany(ctx, "nobody", "Nobody"); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("REST without API key: want ErrUnauthorized, got %v", err)
	}
	admin := api.NewClient(baseURL, apiKey, nil)
	company := "e2e-" + uuid.NewString()[:8]
	seed(t, ctx, admin, company)
	otherCompany := company + "-other"
	if _, err := admin.UpsertCompany(ctx, otherCompany, "Other Co"); err != nil {
		t.Fatalf("seed other company: %v", err)
	}

	// Agent A runs punk-mcp over stdio as checkout/engineering.
	alice := stdioAgent(t, ctx, baseURL, apiKey, company, "checkout")
	// Agent B talks to /mcp over Streamable HTTP as refunds, a sibling team in the same unit.
	bob := httpAgent(t, ctx, baseURL, apiKey, company, "refunds")

	tools, err := alice.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("tools/list: %v", err)
	}
	var names []string
	for _, tool := range tools.Tools {
		names = append(names, tool.Name)
	}
	slices.Sort(names)
	if got := strings.Join(names, ","); got != "archive_fact,get_fact,get_org_hierarchy,list_facts,search_facts,store_fact,verify_fact" {
		t.Fatalf("tools = %s", got)
	}

	var hierarchy struct {
		Hierarchy struct {
			Teams []struct{ Slug string } `json:"teams"`
		} `json:"hierarchy"`
		DefaultContext domain.CallerContext `json:"default_context"`
	}
	call(t, ctx, alice, "get_org_hierarchy", nil, &hierarchy)
	if len(hierarchy.Hierarchy.Teams) != 3 || hierarchy.DefaultContext.TeamSlug != "checkout" {
		t.Fatalf("get_org_hierarchy = %+v", hierarchy)
	}

	type storeOut struct {
		Fact struct {
			ID        string `json:"id"`
			ScopeType string `json:"scope_type"`
			ScopeSlug string `json:"scope_slug"`
			CreatedBy string `json:"created_by"`
		} `json:"fact"`
		Deduplicated bool   `json:"deduplicated"`
		SupersededID string `json:"superseded_id"`
	}
	var teamFact, unitFact, again storeOut
	poolFact := map[string]any{"content": "Checkout service requires pgxpool max 20 connections per pod", "tags": []string{"postgres"}}
	call(t, ctx, alice, "store_fact", poolFact, &teamFact)
	if teamFact.Fact.ScopeType != "team" || teamFact.Fact.ScopeSlug != "checkout" || teamFact.Fact.CreatedBy != "alice" {
		t.Fatalf("team fact = %+v", teamFact)
	}
	call(t, ctx, alice, "store_fact", map[string]any{"content": "Payments deploys use canary rollouts on Tuesdays", "scope_type": "unit"}, &unitFact)
	if unitFact.Fact.ScopeSlug != "payments" {
		t.Fatalf("unit fact = %+v", unitFact)
	}
	call(t, ctx, alice, "store_fact", map[string]any{"content": poolFact["content"], "dedup_mode": "skip"}, &again)
	if !again.Deduplicated || again.Fact.ID != teamFact.Fact.ID {
		t.Fatalf("dedup skip = %+v, want the existing fact %s", again, teamFact.Fact.ID)
	}

	type searchOut struct {
		Results []struct {
			Fact struct {
				ID        string `json:"id"`
				ScopeType string `json:"scope_type"`
				ScopeSlug string `json:"scope_slug"`
			} `json:"fact"`
		} `json:"results"`
	}
	var mine, sibling, shared searchOut
	call(t, ctx, alice, "search_facts", map[string]any{"query": "pgxpool connections per pod"}, &mine)
	if len(mine.Results) == 0 || mine.Results[0].Fact.ID != teamFact.Fact.ID {
		t.Fatalf("alice's search = %+v, want her team fact first", mine)
	}
	call(t, ctx, bob, "search_facts", map[string]any{"query": "pgxpool connections per pod"}, &sibling)
	for _, r := range sibling.Results {
		if r.Fact.ID == teamFact.Fact.ID {
			t.Fatalf("bob (refunds) can see checkout's team fact: %+v", sibling)
		}
	}
	call(t, ctx, bob, "search_facts", map[string]any{"query": "canary rollouts on Tuesdays"}, &shared)
	if len(shared.Results) == 0 || shared.Results[0].Fact.ID != unitFact.Fact.ID {
		t.Fatalf("bob's unit search = %+v, want the payments unit fact", shared)
	}

	// Replace the fact over MCP, then check the old fact's state over REST.
	var replaced storeOut
	call(t, ctx, alice, "store_fact", map[string]any{"content": "Checkout service now allows pgxpool max 30 connections per pod", "supersedes_fact_id": teamFact.Fact.ID}, &replaced)
	if replaced.SupersededID != teamFact.Fact.ID {
		t.Fatalf("supersede = %+v, want it to replace %s", replaced, teamFact.Fact.ID)
	}
	old, err := admin.GetFact(ctx, domain.CallerContext{CompanySlug: company}, uuid.MustParse(teamFact.Fact.ID))
	if err != nil || old.Status != domain.StatusSuperseded {
		t.Fatalf("superseded fact over REST: %+v, %v", old, err)
	}

	// Both transports serve the retired fact by ID, pointing at its replacement.
	for name, agent := range map[string]*mcp.ClientSession{"stdio": alice, "HTTP": bob} {
		var got struct {
			Fact struct {
				Content      string `json:"content"`
				Status       string `json:"status"`
				SupersededBy string `json:"superseded_by"`
			} `json:"fact"`
		}
		call(t, ctx, agent, "get_fact", map[string]any{"id": teamFact.Fact.ID}, &got)
		if got.Fact.Content != poolFact["content"] || got.Fact.Status != "superseded" || got.Fact.SupersededBy != replaced.Fact.ID {
			t.Fatalf("get_fact over %s = %+v, want it superseded by %s", name, got, replaced.Fact.ID)
		}
		res, err := agent.CallTool(ctx, &mcp.CallToolParams{Name: "get_fact", Arguments: map[string]any{"id": teamFact.Fact.ID, "company": otherCompany}})
		if err != nil || !res.IsError {
			t.Fatalf("get_fact over %s from another company: got %+v, %v; want a tool error", name, res, err)
		}
	}

	// Bob verifies a fact Alice stored with a source; Alice sees who checked it and where.
	var sourced storeOut
	cited, checked := strings.Repeat("a", 40), strings.Repeat("b", 40)
	call(t, ctx, alice, "store_fact", map[string]any{"content": "Payments retries webhooks five times", "scope_type": "unit",
		"sources": []map[string]any{{"repo": "https://github.com/acme/payments.git", "path": "retry.go", "commit": cited}}}, &sourced)
	call(t, ctx, bob, "verify_fact", map[string]any{"id": sourced.Fact.ID, "commits": map[string]any{"github.com/acme/payments": checked}}, nil)
	seen, err := admin.GetFact(ctx, domain.CallerContext{CompanySlug: company}, uuid.MustParse(sourced.Fact.ID))
	if err != nil || seen.LastVerifiedAt == nil || seen.LastVerifiedBy != "bob" || seen.LastVerifiedCommits["github.com/acme/payments"] != checked ||
		len(seen.Sources) != 1 || seen.Sources[0].Commit != cited {
		t.Fatalf("verified fact over REST = %+v, %v", seen, err)
	}

	// Archive over MCP; REST listing of the team scope then comes back empty.
	call(t, ctx, alice, "archive_fact", map[string]any{"id": replaced.Fact.ID}, nil)
	listed, err := admin.ListFacts(ctx, domain.ListFactsInput{
		Context:   domain.CallerContext{CompanySlug: company, TeamSlug: "checkout"},
		ScopeType: domain.ScopeTeam,
	})
	if err != nil || len(listed) != 0 {
		t.Fatalf("checkout team facts after archive: %v, %v", listed, err)
	}

	// Tool errors come back as MCP tool errors, not transport failures.
	res, err := alice.CallTool(ctx, &mcp.CallToolParams{Name: "store_fact", Arguments: map[string]any{"content": "x", "scope_type": "squad"}})
	if err != nil || !res.IsError {
		t.Fatalf("invalid scope: got %+v, %v; want a tool error", res, err)
	}

	// A secret is rejected over both MCP transports, and the error doesn't repeat it.
	token := "ghp" + "_" + strings.Repeat("a1B2c3", 6) // split so secret scanners ignore this file
	for name, agent := range map[string]*mcp.ClientSession{"stdio": alice, "http": bob} {
		res, err := agent.CallTool(ctx, &mcp.CallToolParams{Name: "store_fact", Arguments: map[string]any{
			"content": "CI deploy token", "metadata": map[string]any{"ci": map[string]any{"token": token}},
		}})
		if err != nil || !res.IsError {
			t.Fatalf("%s: storing a secret: got %+v, %v; want a tool error", name, res, err)
		}
		raw, err := json.Marshal(res)
		if err != nil || !strings.Contains(string(raw), "metadata.ci.token contains a GitHub token") || strings.Contains(string(raw), token) {
			t.Fatalf("%s: secret rejection = %s, %v; want the field and kind without the value", name, raw, err)
		}
	}

	checkTeamKey(t, ctx, baseURL, admin, company, storageEnv)
}

// checkTeamKey gives agents a key of the checkout team, over both MCP
// transports, and then revokes it (ADR-0021).
func checkTeamKey(t *testing.T, ctx context.Context, baseURL string, admin *api.Client, company string, storageEnv []string) {
	t.Helper()
	keyName := company + "-agents"
	created, err := admin.CreateKey(ctx, domain.CreateKeyInput{Name: keyName, Role: "member", CompanySlug: company, TeamSlug: "checkout"})
	if err != nil {
		t.Fatalf("CreateKey: %v", err)
	}
	agents := map[string]*mcp.ClientSession{
		"stdio": stdioAgent(t, ctx, baseURL, created.Secret, company, "checkout"),
		"http":  httpAgent(t, ctx, baseURL, created.Secret, company, "checkout"),
	}
	for name, agent := range agents {
		var stored struct {
			Fact struct {
				CreatedByKey string `json:"created_by_key"`
			} `json:"fact"`
		}
		call(t, ctx, agent, "store_fact", map[string]any{"content": "Checkout rotates its keys, says " + name}, &stored)
		if stored.Fact.CreatedByKey != keyName {
			t.Fatalf("%s: fact written with a key = %+v, want key %s", name, stored, keyName)
		}
		res, err := agent.CallTool(ctx, &mcp.CallToolParams{Name: "store_fact", Arguments: map[string]any{"content": "not allowed", "team": "refunds"}})
		if err != nil || !res.IsError {
			t.Fatalf("%s: storing another team's fact with a member key: got %+v, %v; want a tool error", name, res, err)
		}

		// A company fact is only found once someone has approved it.
		var proposed struct {
			Fact struct {
				ID     string `json:"id"`
				Status string `json:"status"`
			} `json:"fact"`
		}
		content := "Deploys freeze in December, says " + name
		call(t, ctx, agent, "store_fact", map[string]any{"content": content, "scope_type": "company"}, &proposed)
		if proposed.Fact.Status != "proposed" {
			t.Fatalf("%s: company fact from a member key = %+v, want it proposed", name, proposed)
		}
		found := func() bool {
			t.Helper()
			var out struct {
				Results []struct {
					Fact struct {
						ID string `json:"id"`
					} `json:"fact"`
				} `json:"results"`
			}
			call(t, ctx, agent, "search_facts", map[string]any{"query": content}, &out)
			for _, r := range out.Results {
				if r.Fact.ID == proposed.Fact.ID {
					return true
				}
			}
			return false
		}
		if found() {
			t.Fatalf("%s: search finds a fact nobody has approved", name)
		}
		caller := domain.CallerContext{CompanySlug: company}
		waiting, err := admin.ListProposals(ctx, domain.ListProposalsInput{Context: caller})
		if err != nil || len(waiting) != 1 || waiting[0].ID.String() != proposed.Fact.ID {
			t.Fatalf("%s: ListProposals = %+v, %v", name, waiting, err)
		}
		if _, err := admin.ApproveFact(ctx, caller, waiting[0].ID); err != nil {
			t.Fatalf("%s: ApproveFact: %v", name, err)
		}
		if !found() {
			t.Fatalf("%s: search doesn't find an approved fact", name)
		}
	}

	if storageEnv[0] == "PUNK_STORAGE=postgres" {
		// The keys outlive this punkd. One without PUNK_API_KEY must not ignore them.
		startCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		cmd := exec.CommandContext(startCtx, punkdBin)
		cmd.Env = append(cleanEnv(), append(storageEnv, "PUNK_ADDR="+freeAddr(t), "EMBEDDING_PROVIDER=localhash")...)
		if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "refusing to start without authentication") {
			t.Fatalf("punkd without PUNK_API_KEY on a database with keys: %v\n%s", err, out)
		}
	}

	if _, err := admin.RevokeKey(ctx, keyName); err != nil {
		t.Fatalf("RevokeKey: %v", err)
	}
	if _, err := agents["http"].ListTools(ctx, nil); err == nil {
		t.Fatal("an open MCP session still works after its key was revoked")
	}
}

func seed(t *testing.T, ctx context.Context, c *api.Client, company string) {
	t.Helper()
	steps := []func() error{
		func() error { _, err := c.UpsertCompany(ctx, company, "E2E Co"); return err },
		func() error { _, err := c.UpsertUnit(ctx, company, "payments", "Payments"); return err },
		func() error { _, err := c.UpsertUnit(ctx, company, "growth", "Growth"); return err },
		func() error { _, err := c.UpsertTeam(ctx, company, "payments", "checkout", "Checkout"); return err },
		func() error { _, err := c.UpsertTeam(ctx, company, "payments", "refunds", "Refunds"); return err },
		func() error { _, err := c.UpsertTeam(ctx, company, "growth", "onboarding", "Onboarding"); return err },
		func() error { _, err := c.UpsertFunction(ctx, company, "engineering", "Engineering"); return err },
	}
	for i, step := range steps {
		if err := step(); err != nil {
			t.Fatalf("seed step %d: %v", i, err)
		}
	}
}

// startPunkd runs punkd on a free port and stops it with SIGTERM at cleanup,
// failing the test unless it shuts down cleanly.
func startPunkd(t *testing.T, storageEnv []string) string {
	t.Helper()
	addr := freeAddr(t)
	cmd := exec.Command(punkdBin)
	cmd.Env = append(cleanEnv(), append(storageEnv,
		"PUNK_ADDR="+addr,
		"PUNK_API_KEY="+apiKey,
		"EMBEDDING_PROVIDER=localhash",
	)...)
	var logs syncBuffer
	cmd.Stdout, cmd.Stderr = &logs, &logs
	if err := cmd.Start(); err != nil {
		t.Fatalf("start punkd: %v", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case err := <-exited:
			if err != nil {
				t.Errorf("punkd did not shut down cleanly: %v\n%s", err, logs.String())
			}
		case <-time.After(15 * time.Second):
			_ = cmd.Process.Kill()
			t.Errorf("punkd ignored SIGTERM\n%s", logs.String())
		}
	})

	baseURL := "http://" + addr
	deadline := time.Now().Add(20 * time.Second)
	for {
		resp, err := http.Get(baseURL + "/healthz")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return baseURL
			}
		}
		select {
		case err := <-exited:
			t.Fatalf("punkd exited during startup: %v\n%s", err, logs.String())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("punkd not healthy after 20s\n%s", logs.String())
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// stdioAgent starts punk-mcp as an agent client would, with its org defaults in the environment.
func stdioAgent(t *testing.T, ctx context.Context, baseURL, key, company, team string) *mcp.ClientSession {
	t.Helper()
	cmd := exec.Command(punkMCPBin)
	cmd.Env = append(cleanEnv(),
		"PUNK_URL="+baseURL,
		"PUNK_API_KEY="+key,
		"PUNK_COMPANY="+company,
		"PUNK_TEAM="+team,
		"PUNK_FUNCTION=engineering",
		"PUNK_USER=alice",
		"PUNK_AGENT=e2e-stdio",
	)
	cmd.Stderr = os.Stderr
	session, err := mcp.NewClient(&mcp.Implementation{Name: "e2e-stdio", Version: "1"}, nil).
		Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatalf("connect stdio agent: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

// httpAgent connects to punkd's /mcp endpoint with org context in X-Punk-* headers.
func httpAgent(t *testing.T, ctx context.Context, baseURL, key, company, team string) *mcp.ClientSession {
	t.Helper()
	headers := http.Header{
		"Authorization":  {"Bearer " + key},
		"X-Punk-Company": {company},
		"X-Punk-Team":    {team},
		"X-Punk-User":    {"bob"},
	}
	transport := &mcp.StreamableClientTransport{
		Endpoint:             baseURL + "/mcp",
		HTTPClient:           &http.Client{Transport: headerTransport{headers, http.DefaultTransport}},
		DisableStandaloneSSE: true,
	}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "e2e-http", Version: "1"}, nil).Connect(ctx, transport, nil)
	if err != nil {
		t.Fatalf("connect HTTP agent: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

// call invokes an MCP tool, fails the test on any error, and decodes its structured output into out.
func call(t *testing.T, ctx context.Context, s *mcp.ClientSession, tool string, args map[string]any, out any) {
	t.Helper()
	if args == nil {
		args = map[string]any{}
	}
	res, err := s.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	if res.IsError {
		t.Fatalf("%s returned a tool error: %+v", tool, res.Content)
	}
	if out == nil {
		return
	}
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatalf("%s structured output: %v", tool, err)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		t.Fatalf("%s structured output %s: %v", tool, raw, err)
	}
}

type headerTransport struct {
	headers http.Header
	next    http.RoundTripper
}

func (h headerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	for k, v := range h.headers {
		r.Header[k] = v
	}
	return h.next.RoundTrip(r)
}

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("find free port: %v", err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().String()
}

// cleanEnv is the test's environment without any punkd or provider settings,
// so a developer's own configuration cannot leak into the binaries.
func cleanEnv() []string {
	var out []string
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(key, "PUNK_") || key == "DATABASE_URL" || strings.HasPrefix(key, "EMBEDDING_") ||
			strings.HasPrefix(key, "OPENAI_") || strings.HasPrefix(key, "GEMINI_") || strings.HasPrefix(key, "OLLAMA_") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// syncBuffer collects a subprocess's output safely for printing on failure.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
