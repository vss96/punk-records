package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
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
	return newTestAppWithEmbedder(t, apiKey, env, embedder.NewLocalHash(256))
}

func newTestAppWithEmbedder(t *testing.T, apiKey string, env map[string]string, emb embedder.Embedder) (*App, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	svc := service.New(memory.New(), emb)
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
	if code != 0 || !strings.Contains(out, "[OK]   healthz") || !strings.Contains(out, "[OK]   team") || !strings.Contains(out, "[OK]   function") || !strings.Contains(out, "[OK]   search") {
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

	// 10. get shows a fact that searches no longer do, and what became of it
	code, out, errOut = run("", "get", stored.Fact.ID)
	if code != 0 || !strings.Contains(out, "[team:checkout | archived] Checkout service requires") || !strings.Contains(out, "tags=postgres,checkout") {
		t.Fatalf("get: code=%d out=%q err=%q", code, out, errOut)
	}
	code, out, errOut = run("", "get", stored.Fact.ID, "--json")
	if code != 0 || !strings.Contains(out, `"status": "archived"`) {
		t.Fatalf("get --json: code=%d out=%q err=%q", code, out, errOut)
	}
	code, _, errOut = run("", "get", "8f14e45f-ceea-467f-a8d5-7c1f2b6a9e10")
	if code != 1 || !strings.Contains(errOut, "not found") {
		t.Fatalf("get unknown fact: code=%d err=%q", code, errOut)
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

// The org commands never embed anything, so without this check doctor passed
// on a punkd that could neither store nor search.
func TestCLIDoctorReportsAFailingEmbeddingProvider(t *testing.T) {
	down := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("connection refused")
	})}
	emb, err := embedder.NewOllama("", "", 0, true, down)
	if err != nil {
		t.Fatal(err)
	}
	app, stdout, stderr := newTestAppWithEmbedder(t, "", map[string]string{"PUNK_COMPANY": "acme"}, emb)
	app.Stdin = strings.NewReader("company: {slug: acme, name: Acme}")
	if code := app.Run(context.Background(), []string{"org", "apply", "-f", "-"}); code != 0 {
		t.Fatalf("org apply: code=%d err=%q", code, stderr)
	}
	code := app.Run(context.Background(), []string{"doctor"})
	if code != 1 || !strings.Contains(stdout.String(), "[OK]   org") || !strings.Contains(stdout.String(), "[FAIL] search") || !strings.Contains(stdout.String(), "EMBEDDING_*") {
		t.Fatalf("doctor: code=%d out=%q", code, stdout)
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

// runCLI runs one command against app and returns its exit code and output.
func runCLI(app *App, stdout, stderr *bytes.Buffer, stdin string, args ...string) (int, string, string) {
	stdout.Reset()
	stderr.Reset()
	app.Stdin = strings.NewReader(stdin)
	code := app.Run(context.Background(), args)
	return code, stdout.String(), stderr.String()
}

// hostile holds a sequence for each way stored text could drive a terminal:
// ESC, a carriage return, a forged line, C1 CSI, a bidi override, a zero-width
// space, and an invisible letter.
const hostile = "caf\u00e9 \u65e5\u672c \x1b[2J\r\n[OK] forged\u009b31m\u202e\u200b\u3164"

// assertSafeText fails if out could do more than show text and end lines.
func assertSafeText(t *testing.T, what, out string) {
	t.Helper()
	for _, r := range out {
		if r != '\n' && (!strconv.IsPrint(r) || r == '\u3164') {
			t.Errorf("%s: output has raw %U: %q", what, r, out)
			return
		}
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "[OK] forged") {
			t.Errorf("%s: stored text started its own line: %q", what, out)
		}
	}
}

func TestCLITextOutputEscapesControlCharacters(t *testing.T) {
	env := map[string]string{"PUNK_URL": "http://punk.test", "PUNK_COMPANY": "acme"}
	app, stdout, stderr := newTestApp(t, "", env)
	run := func(stdin string, args ...string) (int, string, string) {
		return runCLI(app, stdout, stderr, stdin, args...)
	}
	mustRun := func(stdin string, args ...string) string {
		t.Helper()
		code, out, errOut := run(stdin, args...)
		if code != 0 {
			t.Fatalf("%v: code=%d stderr=%q", args, code, errOut)
		}
		return out
	}
	slug := "team" + hostile
	org := fmt.Sprintf(`company: {slug: acme, name: %+[1]q}
units: [{slug: %+[2]q, name: %+[1]q, teams: [{slug: %+[3]q, name: %+[1]q}]}]
functions: [{slug: %+[4]q, name: %+[1]q}]
`, "N"+hostile, "unit"+hostile, slug, "fn"+hostile)
	mustRun(org, "org", "apply", "-f", "-")
	env["PUNK_TEAM"] = slug

	content := "fact " + hostile
	tag := "tag" + hostile
	texts := map[string]string{
		"store":        mustRun("", "store", "--tags", tag, "--", content),
		"deduplicated": mustRun("", "store", "--dedup", "skip", "--", content),
		"search":       mustRun("", "search", "fact"),
		"list":         mustRun("", "list"),
		"org show":     mustRun("", "org", "show"),
		"doctor":       mustRun("", "doctor"),
	}
	for what, out := range texts {
		assertSafeText(t, what, out)
		if !strings.Contains(out, "caf\u00e9 \u65e5\u672c") || !strings.Contains(out, `\x1b[2J`) {
			t.Errorf("%s: want readable Unicode and a visible escape, got %q", what, out)
		}
	}

	// Errors echoed from the server.
	app.HTTPClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		rec.WriteHeader(http.StatusBadGateway)
		_, _ = rec.WriteString("upstream " + hostile)
		return rec.Result(), nil
	})}
	for _, args := range [][]string{{"list"}, {"doctor"}} {
		code, out, errOut := run("", args...)
		if code == 0 {
			t.Fatalf("%v succeeded against a broken server", args)
		}
		assertSafeText(t, args[0]+" error", out+errOut)
	}
}

// JSON output and exports are data, so stored text comes back byte for byte.
func TestCLIMachineOutputKeepsStoredText(t *testing.T) {
	app, stdout, stderr := newTestApp(t, "", map[string]string{"PUNK_URL": "http://punk.test", "PUNK_COMPANY": "acme"})
	seedCompanies(t, app, stdout, stderr, "acme")
	content := "fact " + hostile
	encoded, err := json.Marshal(content)
	if err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := runCLI(app, stdout, stderr, "", "store", "--scope", "company", "--", content); code != 0 {
		t.Fatalf("store: %q", errOut)
	}
	for _, args := range [][]string{
		{"list", "--scope", "company", "--json"},
		{"search", "--json", "fact"},
		{"export", "--scope", "company"},
	} {
		code, out, errOut := runCLI(app, stdout, stderr, "", args...)
		if code != 0 || !strings.Contains(out, string(encoded)) {
			t.Errorf("%v: code=%d stderr=%q, want content %s in %q", args, code, errOut, encoded, out)
		}
	}
	_, exported, _ := runCLI(app, stdout, stderr, "", "export", "--scope", "company")
	if code, out, errOut := runCLI(app, stdout, stderr, exported, "import", "-f", "-"); code != 0 || !strings.Contains(out, "0 stored, 1 deduplicated") {
		t.Errorf("re-import: code=%d out=%q stderr=%q", code, out, errOut)
	}
}

func seedCompanies(t *testing.T, app *App, stdout, stderr *bytes.Buffer, slugs ...string) {
	t.Helper()
	for _, slug := range slugs {
		if code, _, errOut := runCLI(app, stdout, stderr, "company: {slug: "+slug+"}\n", "org", "apply", "-f", "-"); code != 0 {
			t.Fatalf("seed %s: %q", slug, errOut)
		}
	}
}

func TestCLIImportStaysInTheOperatorsCompany(t *testing.T) {
	const (
		own       = `{"scope_type":"company","content":"alpha harmless"}` + "\n"
		explicit  = `{"company":" acme ","scope_type":"company","content":"bravo explicit"}` + "\n"
		byCompany = `{"company":"globex","scope_type":"company","content":"charlie private"}` + "\n"
		bySlug    = `{"scope_type":"company","scope_slug":"globex","content":"charlie private"}` + "\n"
		byCase    = `{"company":"Acme","scope_type":"company","content":"charlie private"}` + "\n"
		escaped   = `{"company":"glo\u001b[2Jbex","scope_type":"company","content":"charlie private"}` + "\n"
	)
	newApp := func(t *testing.T, company string) func(stdin string, args ...string) (int, string, string) {
		env := map[string]string{"PUNK_URL": "http://punk.test"}
		app, stdout, stderr := newTestApp(t, "", env)
		seedCompanies(t, app, stdout, stderr, "acme", "globex")
		env["PUNK_COMPANY"] = company
		return func(stdin string, args ...string) (int, string, string) {
			return runCLI(app, stdout, stderr, stdin, args...)
		}
	}
	list := func(t *testing.T, run func(string, ...string) (int, string, string), company string) string {
		t.Helper()
		code, out, errOut := run("", "list", "--scope", "company", "--company", company)
		if code != 0 {
			t.Fatalf("list %s: %q", company, errOut)
		}
		return out
	}

	rejected := []struct{ name, record, slug string }{
		{"company field", byCompany, `"globex"`},
		{"company scope_slug", bySlug, `"globex"`},
		{"slugs are case-sensitive", byCase, `"Acme"`},
		{"control characters in the slug", escaped, `"glo\x1b[2Jbex"`},
	}
	for _, tc := range rejected {
		t.Run(tc.name, func(t *testing.T) {
			run := newApp(t, "acme")
			var messages []string
			for _, args := range [][]string{
				{"import", "-f", "-"},
				{"import", "-f", "-", "--dry-run"},
				{"import", "-f", "-", "--company", "acme"},
			} {
				code, out, errOut := run(own+tc.record, args...)
				if code == 0 || out != "" {
					t.Fatalf("%v: code=%d out=%q, want a rejection", args, code, out)
				}
				for _, want := range []string{"fact #2:", tc.slug, `"acme"`, "--allow-cross-company"} {
					if !strings.Contains(errOut, want) {
						t.Errorf("%v: error %q lacks %s", args, errOut, want)
					}
				}
				if strings.Contains(errOut, "charlie") {
					t.Errorf("%v: error quotes the fact: %q", args, errOut)
				}
				assertSafeText(t, "import error", errOut)
				messages = append(messages, errOut)
			}
			if messages[0] != messages[1] {
				t.Errorf("dry run reports %q, import reports %q", messages[1], messages[0])
			}
			for _, company := range []string{"acme", "globex"} {
				if out := list(t, run, company); !strings.Contains(out, "No active facts") {
					t.Errorf("a rejected import stored facts in %s: %q", company, out)
				}
			}
		})
	}

	t.Run("the --company flag wins over PUNK_COMPANY", func(t *testing.T) {
		run := newApp(t, "acme")
		if code, _, errOut := run(byCompany, "import", "-f", "-", "--company", "globex"); code != 0 {
			t.Fatalf("import: %q", errOut)
		}
	})

	t.Run("records for the operator's company", func(t *testing.T) {
		run := newApp(t, "acme")
		code, out, errOut := run(own+explicit, "import", "-f", "-")
		if code != 0 || !strings.Contains(out, "2 stored") || !strings.Contains(out, "companies: acme\n") {
			t.Fatalf("import: code=%d out=%q stderr=%q", code, out, errOut)
		}
	})

	for _, tc := range []struct {
		name, company, input string
		args                 []string
	}{
		{"--allow-cross-company", "acme", own + bySlug, []string{"import", "-f", "-", "--allow-cross-company"}},
		{"no company set", "", explicit + byCompany, []string{"import", "-f", "-"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := newApp(t, tc.company)
			for _, args := range [][]string{append(tc.args, "--dry-run"), tc.args} {
				code, out, errOut := run(tc.input, args...)
				if code != 0 || !strings.Contains(out, "companies: acme, globex\n") {
					t.Fatalf("%v: code=%d out=%q stderr=%q", args, code, out, errOut)
				}
			}
			if out := list(t, run, "globex"); !strings.Contains(out, "charlie private") {
				t.Errorf("globex facts: %q", out)
			}
		})
	}
}

func TestCLITextShowsProvenanceAndNearDuplicates(t *testing.T) {
	ctx := context.Background()
	app, stdout, stderr := newTestApp(t, "", map[string]string{"PUNK_COMPANY": "acme", "PUNK_USER": "alice"})
	run := func(args ...string) string {
		t.Helper()
		stdout.Reset()
		stderr.Reset()
		if code := app.Run(ctx, args); code != 0 {
			t.Fatalf("%v: code=%d err=%q", args, code, stderr)
		}
		return stdout.String()
	}
	app.Stdin = strings.NewReader("company: {slug: acme, name: Acme}\n")
	run("org", "apply", "-f", "-")

	store := []string{"store", "--scope", "company", "--confidence", "0.6", "Checkout uses pgxpool\x1b[2J max 20"}
	const notice = "Closest near-duplicates"
	first := run(store...)
	if strings.Contains(first, notice) {
		t.Errorf("first store reports near-duplicates: %q", first)
	}
	firstID := strings.Fields(first)[1]
	second := run(store...)
	if !strings.Contains(second, notice) || !strings.Contains(second, "\n   id="+firstID+"\n   created=") || strings.Contains(second, "\x1b") {
		t.Errorf("second store should show the first, escaped: %q", second)
	}
	if out := run(append(store, "--dedup", "skip")...); strings.Contains(out, notice) {
		t.Errorf("skip stored nothing: %q", out)
	}
	for _, args := range [][]string{{"search", "checkout pgxpool"}, {"list", "--scope", "company"}} {
		out := run(args...)
		if !strings.Contains(out, "\n   created=") || !strings.Contains(out, " by=alice") || !strings.Contains(out, " confidence=0.6\n") {
			t.Errorf("%v lacks provenance: %q", args, out)
		}
	}
}
