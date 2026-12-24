package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
  - slug: growth
    name: Growth Unit
    teams:
      - slug: onboarding
        name: Onboarding Team
functions:
  - slug: engineering
    name: Engineering
`
	code, out, errOut = run(manifest, "org", "apply", "-f", "-")
	if code != 0 || !strings.Contains(out, `Applied org "acme": 2 unit(s), 3 team(s), 1 function(s)`) {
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

	// 7. store with interspersed flags after positional content + TTL
	code, out, errOut = run("", "store", "Checkout service requires pgxpool max 20 connections per pod", "--tags", "postgres,checkout", "--ttl-hours", "48", "--json")
	if code != 0 {
		t.Fatalf("store interspersed: code=%d out=%q err=%q", code, out, errOut)
	}
	var stored struct {
		Fact struct {
			ID      string   `json:"id"`
			Content string   `json:"content"`
			Tags    []string `json:"tags"`
		} `json:"fact"`
	}
	if err := json.Unmarshal([]byte(out), &stored); err != nil || stored.Fact.ID == "" {
		t.Fatalf("unmarshal store json: err=%v out=%q", err, out)
	}
	if strings.Contains(stored.Fact.Content, "--tags") || len(stored.Fact.Tags) != 2 {
		t.Fatalf("interspersed flags leaked into content: %+v", stored.Fact)
	}

	// Search with flags after positional query
	code, out, errOut = run("", "search", "pgxpool connection limit", "--min-similarity", "0.05")
	if code != 0 || !strings.Contains(out, stored.Fact.ID) {
		t.Fatalf("search interspersed: code=%d out=%q err=%q", code, out, errOut)
	}

	// Negative --min-similarity and non-positive --ttl-hours must fail explicitly
	code, _, _ = run("", "search", "--min-similarity", "-0.5", "pgxpool")
	if code == 0 {
		t.Fatal("expected negative --min-similarity to fail")
	}
	code, _, _ = run("", "store", "--ttl-hours", "-5", "bad ttl fact")
	if code == 0 {
		t.Fatal("expected negative --ttl-hours to fail")
	}

	// Context override: --unit growth clears inherited PUNK_TEAM=checkout
	code, out, errOut = run("", "store", "--scope", "unit", "--unit", "growth", "Growth services use Redis")
	if code != 0 || !strings.Contains(out, "[unit:growth]") {
		t.Fatalf("store with --unit override: code=%d out=%q err=%q", code, out, errOut)
	}

	code, out, errOut = run("", "list")
	if code != 0 || !strings.Contains(out, stored.Fact.ID) {
		t.Fatalf("list: code=%d out=%q err=%q", code, out, errOut)
	}

	// 8. export --all-scopes to file (atomic write + TTL preserved) -> re-import dedup
	code, out, errOut = run("", "store", "--scope", "company", "Postmortem template lives in Notion")
	if code != 0 {
		t.Fatalf("store company fact: code=%d out=%q err=%q", code, out, errOut)
	}

	exportFile := filepath.Join(t.TempDir(), "export.jsonl")
	code, out, errOut = run("", "export", "--all-scopes", "--output", exportFile)
	if code != 0 || !strings.Contains(out, "Exported 3 fact(s)") {
		t.Fatalf("export --output: code=%d out=%q err=%q", code, out, errOut)
	}
	exportedBytes, err := os.ReadFile(exportFile)
	if err != nil {
		t.Fatalf("read exported file: %v", err)
	}
	exportedJSONL := string(exportedBytes)
	lines := strings.Split(strings.TrimSpace(exportedJSONL), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 exported JSONL lines, got %d:\n%s", len(lines), exportedJSONL)
	}
	if !strings.Contains(exportedJSONL, `"ttl_hours":`) {
		t.Fatalf("expected exported JSONL to preserve ttl_hours:\n%s", exportedJSONL)
	}

	// Re-importing the exact export with default --dedup=skip should deduplicate all 3!
	code, out, errOut = run(exportedJSONL, "import", "-f", "-")
	if code != 0 || !strings.Contains(out, "0 stored, 3 deduplicated") {
		t.Fatalf("re-import dedup: code=%d out=%q err=%q", code, out, errOut)
	}

	// Import from commented JSONL, pretty JSON object, JSON array, and YAML list (with conflicting PUNK_UNIT in env)
	env["PUNK_UNIT"] = "payments"
	commentedJSONL := "# header comment\n{\"scope_type\":\"team\",\"scope_slug\":\"onboarding\",\"content\":\"Onboarding runs weekly A/B experiments\"}\n"
	code, out, errOut = run(commentedJSONL, "import", "-f", "-")
	if code != 0 || !strings.Contains(out, "1 stored, 0 deduplicated") {
		t.Fatalf("import commented JSONL across units: code=%d out=%q err=%q", code, out, errOut)
	}

	prettyJSON := "{\n  \"scope_type\": \"function\",\n  \"function\": \"engineering\",\n  \"content\": \"Engineering uses conventional commits\"\n}\n"
	code, out, errOut = run(prettyJSON, "import", "-f", "-")
	if code != 0 || !strings.Contains(out, "1 stored, 0 deduplicated") {
		t.Fatalf("import pretty JSON: code=%d out=%q err=%q", code, out, errOut)
	}

	jsonArray := `[{"scope_type":"unit","unit":"payments","content":"Payments services deploy on Tuesdays only","tags":["deploy"]}]`
	code, out, errOut = run(jsonArray, "import", "-f", "-")
	if code != 0 || !strings.Contains(out, "1 stored, 0 deduplicated") {
		t.Fatalf("import JSON array: code=%d out=%q err=%q", code, out, errOut)
	}

	// 9. archive
	code, out, errOut = run("", "archive", stored.Fact.ID)
	if code != 0 || !strings.Contains(out, "Archived fact "+stored.Fact.ID) {
		t.Fatalf("archive: code=%d out=%q err=%q", code, out, errOut)
	}
}

func TestCLIDoctorChecksAuthWithoutCompany(t *testing.T) {
	ctx := context.Background()

	// Without PUNK_COMPANY and with wrong API key, doctor must fail auth check.
	appBad, stdout, _ := newTestApp(t, "secret-key", map[string]string{
		"PUNK_URL":     "http://punk.test",
		"PUNK_API_KEY": "wrong-key",
	})
	if code := appBad.Run(ctx, []string{"doctor"}); code == 0 || !strings.Contains(stdout.String(), "[FAIL] auth") {
		t.Fatalf("doctor bad auth without company: code=%d out=%q", code, stdout.String())
	}

	// With valid API key and no PUNK_COMPANY, doctor passes auth and warns on context.
	appGood, stdout, stderr := newTestApp(t, "secret-key", map[string]string{
		"PUNK_URL":     "http://punk.test",
		"PUNK_API_KEY": "secret-key",
	})
	if code := appGood.Run(ctx, []string{"doctor"}); code != 0 || !strings.Contains(stdout.String(), "[OK]   auth") || !strings.Contains(stdout.String(), "[WARN] context") {
		t.Fatalf("doctor good auth without company: code=%d out=%q err=%q", code, stdout.String(), stderr.String())
	}
}

func TestCLIImportValidationAndStrayArgs(t *testing.T) {
	ctx := context.Background()
	env := map[string]string{
		"PUNK_URL":     "http://punk.test",
		"PUNK_COMPANY": "acme",
		"PUNK_TEAM":    "checkout",
	}
	app, _, stderr := newTestApp(t, "", env)

	cases := []struct {
		name  string
		input string
		want  string
	}{
		{"unknown JSONL field", `{"content":"ok","scope":"unit"}` + "\n", "unknown field"},
		{"unknown YAML field", "- content: ok\n  ttl: 24\n", "ttl"},
		{"empty JSON wrapper", `{"facts": []}`, "no facts found"},
		{"invalid scope_type in dry-run", `{"content":"ok","scope_type":"squad"}`, "invalid scope_type"},
		{"out-of-range confidence in dry-run", `{"content":"ok","confidence":5}`, "confidence"},
		{"out-of-range ttl in dry-run", `{"content":"ok","ttl_hours":-1}`, "ttl_hours"},
		{"missing function slug in dry-run", `{"content":"ok","scope_type":"function"}`, "function scope requires"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stderr.Reset()
			app.Stdin = strings.NewReader(tc.input)
			code := app.Run(ctx, []string{"import", "--dry-run", "-f", "-"})
			if code == 0 || !strings.Contains(stderr.String(), tc.want) {
				t.Fatalf("import --dry-run (%s): code=%d stderr=%q, want %q", tc.name, code, stderr.String(), tc.want)
			}
		})
	}

	// Stray positional arguments must be rejected by commands that take none.
	for _, args := range [][]string{
		{"doctor", "extra"},
		{"init", "extra"},
		{"list", "extra"},
		{"export", "extra"},
		{"import", "-f", "-", "extra"},
		{"org", "show", "extra"},
	} {
		stderr.Reset()
		if code := app.Run(ctx, args); code == 0 || !strings.Contains(stderr.String(), "unexpected argument") {
			t.Fatalf("%v: expected unexpected argument error, got code=%d stderr=%q", args, code, stderr.String())
		}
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

	// Default mode does not embed raw secret tok.
	cases := []struct {
		client string
		wants  []string
		forbid string
	}{
		{"claude", []string{"claude mcp add punk-records", "PUNK_URL=https://punk.internal", `"PUNK_API_KEY=$PUNK_API_KEY"`, "-- punk-mcp"}, "tok"},
		{"cursor", []string{`"mcpServers"`, `"command": "punk-mcp"`, `"PUNK_COMPANY": "acme"`}, `"tok"`},
		{"vscode", []string{`"servers"`, `"inputs"`, `"${input:punkApiKey}"`, `"PUNK_TEAM": "checkout"`}, `"tok"`},
		{"codex", []string{"[mcp_servers.punk-records]", `command = "punk-mcp"`, `PUNK_URL = "https://punk.internal"`}, `"tok"`},
		{"http", []string{`"url": "https://punk.internal/mcp"`, `"X-Punk-Company": "acme"`}, "Bearer tok"},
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
			if tc.forbid != "" && strings.Contains(stdout.String(), tc.forbid) {
				t.Errorf("init --client %s leaked secret %q:\n%s", tc.client, tc.forbid, stdout.String())
			}
		})
	}

	// Explicit --include-api-key embeds the key and warns on stderr.
	stdout.Reset()
	stderr.Reset()
	if code := app.Run(ctx, []string{"init", "--client", "http", "--include-api-key"}); code != 0 {
		t.Fatalf("init --include-api-key failed: %q", stderr.String())
	}
	if !strings.Contains(stdout.String(), `"Authorization": "Bearer tok"`) || !strings.Contains(stderr.String(), "warning:") {
		t.Fatalf("unexpected --include-api-key output=%q stderr=%q", stdout.String(), stderr.String())
	}

	// Non-bare TOML server names are quoted in codex output.
	stdout.Reset()
	stderr.Reset()
	if code := app.Run(ctx, []string{"init", "--client", "codex", "--name", "acme.punk records"}); code != 0 {
		t.Fatalf("init codex quoted key failed: %q", stderr.String())
	}
	if !strings.Contains(stdout.String(), `[mcp_servers."acme.punk records"]`) {
		t.Fatalf("expected quoted TOML table key, got:\n%s", stdout.String())
	}
}

// Import checks every fact for secrets before storing any, and no error quotes
// a fact's content: it says which fact to look at instead.
func TestCLIRejectsSecretsWithoutQuotingThem(t *testing.T) {
	ctx := context.Background()
	app, stdout, stderr := newTestApp(t, "", map[string]string{
		"PUNK_URL":     "http://punk.test",
		"PUNK_COMPANY": "acme",
		"PUNK_TEAM":    "checkout",
	})
	app.Stdin = strings.NewReader("company: {slug: acme, name: Acme}\nunits:\n  - slug: payments\n    name: Payments\n    teams:\n      - {slug: checkout, name: Checkout}\n")
	if code := app.Run(ctx, []string{"org", "apply", "-f", "-"}); code != 0 {
		t.Fatalf("org apply: code=%d stderr=%q", code, stderr.String())
	}
	token := "ghp" + "_" + strings.Repeat("a1B2c3", 6) // split so secret scanners ignore this file

	run := func(input string, args ...string) string {
		t.Helper()
		stdout.Reset()
		stderr.Reset()
		app.Stdin = strings.NewReader(input)
		if code := app.Run(ctx, args); code == 0 {
			t.Fatalf("%v succeeded, want a rejection", args[0])
		}
		if out := stdout.String() + stderr.String(); strings.Contains(out, token[:12]) {
			t.Fatalf("%v output leaks the token: %q", args[0], out)
		}
		return stderr.String()
	}

	if got := run("", "store", token); !strings.Contains(got, "content contains a GitHub token") {
		t.Fatalf("store: %q", got)
	}
	jsonl := `{"content":"a harmless fact"}` + "\n" + `{"content":"` + token + ` deploys"}` + "\n"
	for _, args := range [][]string{{"import", "-f", "-"}, {"import", "--dry-run", "-f", "-"}} {
		if got := run(jsonl, args...); !strings.Contains(got, "fact #2: content contains a GitHub token") {
			t.Fatalf("%v: %q", args, got)
		}
	}
	// Another defect in the same fact is reported first, still without quoting it.
	if got := run(`{"content":"`+token+`","confidence":5}`, "import", "-f", "-"); !strings.Contains(got, "fact #1: confidence") {
		t.Fatalf("import with a bad confidence: %q", got)
	}

	stdout.Reset()
	if code := app.Run(ctx, []string{"list"}); code != 0 || strings.Contains(stdout.String(), "harmless") {
		t.Fatalf("a rejected import stored facts: code=%d %q", code, stdout.String())
	}
}
