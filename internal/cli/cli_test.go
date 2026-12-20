package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vss96/punk-records/internal/api"
	"github.com/vss96/punk-records/internal/embedder"
	"github.com/vss96/punk-records/internal/service"
	"github.com/vss96/punk-records/internal/store/memory"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func newTestApp(t *testing.T, apiKey string, env map[string]string) (*App, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	svc := service.New(memory.New(), embedder.NewLocalHash(256))
	srv := api.NewServer(svc, apiKey, nil)
	handler := srv.Handler()

	httpClient := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			return rec.Result(), nil
		}),
	}

	var stdout, stderr bytes.Buffer
	app := &App{
		Stdin:      strings.NewReader(""),
		Stdout:     &stdout,
		Stderr:     &stderr,
		HTTPClient: httpClient,
		Getenv: func(k string) string {
			return env[k]
		},
	}
	return app, &stdout, &stderr
}

func TestCLIFullWorkflow(t *testing.T) {
	ctx := context.Background()
	env := map[string]string{
		"PUNK_URL":      "http://punk.test",
		"PUNK_API_KEY":  "secret-key",
		"PUNK_COMPANY":  "acme",
		"PUNK_TEAM":     "checkout",
		"PUNK_FUNCTION": "engineering",
		"PUNK_USER":     "alice",
	}
	app, stdout, stderr := newTestApp(t, "secret-key", env)

	run := func(stdin string, args ...string) (int, string, string) {
		stdout.Reset()
		stderr.Reset()
		app.Stdin = strings.NewReader(stdin)
		code := app.Run(ctx, args)
		return code, stdout.String(), stderr.String()
	}

	// 1. version
	code, out, errOut := run("", "version")
	if code != 0 || !strings.HasPrefix(out, "punk ") {
		t.Fatalf("version: code=%d out=%q err=%q", code, out, errOut)
	}

	// 2. doctor fails before org is seeded
	code, out, _ = run("", "doctor")
	if code == 0 || !strings.Contains(out, "[FAIL] org") {
		t.Fatalf("doctor before seed: code=%d out=%q", code, out)
	}

	// 3. org apply from stdin (YAML)
	manifest := `
company:
  slug: acme
  name: Acme Corp
units:
  - slug: payments
    name: Payments Unit
    teams:
      - slug: checkout
        name: Checkout Team
      - slug: refunds
        name: Refunds Team
functions:
  - slug: engineering
    name: Engineering
`
	code, out, errOut = run(manifest, "org", "apply", "-f", "-")
	if code != 0 || !strings.Contains(out, `Applied org "acme": 1 unit(s), 2 team(s), 1 function(s)`) {
		t.Fatalf("org apply: code=%d out=%q err=%q", code, out, errOut)
	}

	// 4. doctor passes after seeding
	code, out, errOut = run("", "doctor")
	if code != 0 || !strings.Contains(out, "[OK]   healthz") || !strings.Contains(out, "[OK]   team") || !strings.Contains(out, "[OK]   function") {
		t.Fatalf("doctor after seed: code=%d out=%q err=%q", code, out, errOut)
	}

	// 5. doctor catches unknown team
	code, out, _ = run("", "doctor", "--team", "nonexistent")
	if code == 0 || !strings.Contains(out, "[FAIL] team") {
		t.Fatalf("doctor bad team: code=%d out=%q", code, out)
	}

	// 6. org show in text, yaml, and json
	code, out, errOut = run("", "org", "show")
	if code != 0 || !strings.Contains(out, "Acme Corp (acme)") || !strings.Contains(out, "checkout") {
		t.Fatalf("org show text: code=%d out=%q err=%q", code, out, errOut)
	}
	code, out, errOut = run("", "org", "show", "--format", "yaml")
	if code != 0 || !strings.Contains(out, "slug: acme") || !strings.Contains(out, "slug: checkout") {
		t.Fatalf("org show yaml: code=%d out=%q err=%q", code, out, errOut)
	}

	// 7. store + search + list + archive
	code, out, errOut = run("", "store", "--tags", "postgres,checkout", "--json", "Checkout service requires pgxpool max 20 connections per pod")
	if code != 0 {
		t.Fatalf("store: code=%d out=%q err=%q", code, out, errOut)
	}
	var stored struct {
		Fact struct {
			ID string `json:"id"`
		} `json:"fact"`
	}
	if err := json.Unmarshal([]byte(out), &stored); err != nil || stored.Fact.ID == "" {
		t.Fatalf("unmarshal store json: err=%v out=%q", err, out)
	}

	code, out, errOut = run("", "search", "--min-similarity", "0.05", "pgxpool connection limit")
	if code != 0 || !strings.Contains(out, stored.Fact.ID) {
		t.Fatalf("search: code=%d out=%q err=%q", code, out, errOut)
	}

	code, out, errOut = run("", "list")
	if code != 0 || !strings.Contains(out, stored.Fact.ID) {
		t.Fatalf("list: code=%d out=%q err=%q", code, out, errOut)
	}

	// 8. export --all-scopes -> import (with dedup skip)
	code, out, errOut = run("", "store", "--scope", "company", "Postmortem template lives in Notion")
	if code != 0 {
		t.Fatalf("store company fact: code=%d out=%q err=%q", code, out, errOut)
	}

	code, exportedJSONL, errOut := run("", "export", "--all-scopes")
	if code != 0 {
		t.Fatalf("export --all-scopes: code=%d out=%q err=%q", code, exportedJSONL, errOut)
	}
	lines := strings.Split(strings.TrimSpace(exportedJSONL), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 exported JSONL lines, got %d:\n%s", len(lines), exportedJSONL)
	}

	// Re-importing the exact export with default --dedup=skip should deduplicate both!
	code, out, errOut = run(exportedJSONL, "import", "-f", "-")
	if code != 0 || !strings.Contains(out, "0 stored, 2 deduplicated") {
		t.Fatalf("re-import dedup: code=%d out=%q err=%q", code, out, errOut)
	}

	// Import from YAML list targeting unit and function scopes.
	yamlFacts := `
- scope_type: unit
  unit: payments
  content: Payments services deploy on Tuesdays only
  tags: [deploy]
- scope_type: function
  function: engineering
  content: Engineering uses conventional commits
`
	code, out, errOut = run(yamlFacts, "import", "-f", "-")
	if code != 0 || !strings.Contains(out, "2 stored, 0 deduplicated") {
		t.Fatalf("import YAML: code=%d out=%q err=%q", code, out, errOut)
	}

	// 9. archive
	code, out, errOut = run("", "archive", stored.Fact.ID)
	if code != 0 || !strings.Contains(out, "Archived fact "+stored.Fact.ID) {
		t.Fatalf("archive: code=%d out=%q err=%q", code, out, errOut)
	}
}

func TestCLIInitClients(t *testing.T) {
	ctx := context.Background()
	env := map[string]string{
		"PUNK_URL":      "https://punk.internal",
		"PUNK_API_KEY":  "tok",
		"PUNK_COMPANY":  "acme",
		"PUNK_TEAM":     "checkout",
		"PUNK_FUNCTION": "engineering",
	}
	app, stdout, stderr := newTestApp(t, "", env)

	cases := []struct {
		client string
		wants  []string
	}{
		{"claude", []string{"claude mcp add punk-records", "PUNK_URL=https://punk.internal", "-- punk-mcp"}},
		{"cursor", []string{`"mcpServers"`, `"command": "punk-mcp"`, `"PUNK_COMPANY": "acme"`}},
		{"vscode", []string{`"servers"`, `"type": "stdio"`, `"PUNK_TEAM": "checkout"`}},
		{"codex", []string{"[mcp_servers.punk-records]", `command = "punk-mcp"`, `PUNK_URL = "https://punk.internal"`}},
		{"http", []string{`"url": "https://punk.internal/mcp"`, `"Authorization": "Bearer tok"`, `"X-Punk-Company": "acme"`}},
	}

	for _, tc := range cases {
		t.Run(tc.client, func(t *testing.T) {
			stdout.Reset()
			stderr.Reset()
			code := app.Run(ctx, []string{"init", "--client", tc.client})
			if code != 0 {
				t.Fatalf("init --client %s: code=%d err=%q", tc.client, code, stderr.String())
			}
			for _, want := range tc.wants {
				if !strings.Contains(stdout.String(), want) {
					t.Errorf("init --client %s output missing %q:\n%s", tc.client, want, stdout.String())
				}
			}
		})
	}
}
