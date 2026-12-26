// Package cli implements the `punk` command-line tool for operators and developers.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/vss96/punk-records/internal/api"
	"github.com/vss96/punk-records/internal/config"
	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/version"
)

// App holds I/O streams, environment lookup, and an optional HTTP client for testing.
type App struct {
	Stdin      io.Reader
	Stdout     io.Writer
	Stderr     io.Writer
	Getenv     func(string) string
	HTTPClient *http.Client
}

// Run executes the punk CLI with the given arguments and returns a process exit code.
func Run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string) int {
	app := &App{
		Stdin:  stdin,
		Stdout: stdout,
		Stderr: stderr,
		Getenv: getenv,
	}
	return app.Run(ctx, args)
}

// Run executes the CLI command described by args.
func (a *App) Run(ctx context.Context, args []string) int {
	if a.Getenv == nil {
		a.Getenv = os.Getenv
	}
	if a.Stdin == nil {
		a.Stdin = strings.NewReader("")
	}
	if a.Stdout == nil {
		a.Stdout = io.Discard
	}
	if a.Stderr == nil {
		a.Stderr = io.Discard
	}

	if len(args) == 0 {
		a.printRootUsage(a.Stdout)
		return 0
	}

	var err error
	switch args[0] {
	case "-h", "--help", "help":
		a.printRootUsage(a.Stdout)
		return 0
	case "-version", "--version", "version":
		_, _ = fmt.Fprintln(a.Stdout, version.Format("punk"))
		return 0
	case "doctor":
		err = a.runDoctor(ctx, args[1:])
	case "init":
		err = a.runInit(args[1:])
	case "org":
		err = a.runOrg(ctx, args[1:])
	case "keys":
		err = a.runKeys(ctx, args[1:])
	case "search":
		err = a.runSearch(ctx, args[1:])
	case "store":
		err = a.runStore(ctx, args[1:])
	case "list":
		err = a.runList(ctx, args[1:])
	case "get":
		err = a.runGet(ctx, args[1:])
	case "archive":
		err = a.runArchive(ctx, args[1:])
	case "review":
		err = a.runReview(ctx, args[1:])
	case "verify":
		err = a.runVerify(ctx, args[1:])
	case "export":
		err = a.runExport(ctx, args[1:])
	case "import":
		err = a.runImport(ctx, args[1:])
	case "reembed":
		err = a.runReembed(ctx, args[1:])
	default:
		_, _ = fmt.Fprintf(a.Stderr, "unknown command %q\n\n", args[0])
		a.printRootUsage(a.Stderr)
		return 2
	}

	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		printText(a.Stderr, "error: %v\n", err)
		return 1
	}
	return 0
}

func (a *App) printRootUsage(w io.Writer) {
	_, _ = fmt.Fprint(w, `punk — CLI for Punk Records

Usage:
  punk <command> [flags]

Commands:
  doctor      Verify punkd connectivity, auth, org context, and embeddings
  init        Generate MCP client config for Claude Code, Cursor, VS Code, Codex, or HTTP
  org         Manage org hierarchy (apply, show)
  keys        Create, list, and revoke named API keys
  search      Search facts using weighted upward cascade
  store       Store a new fact
  list        List active facts in a scope
  get         Show one fact by UUID, with its status and sources
  archive     Archive a fact by UUID
  review      List, approve, and reject facts that wait for review
  verify      Compare a fact's sources with a local checkout, and record that it still holds
  export      Export active facts to JSONL
  import      Import facts from JSONL, JSON, or YAML
  reembed     Make facts searchable again after punkd's embedding model changed
  version     Print version information

Environment defaults (overridable by flags):
  PUNK_URL        punkd base URL (default http://localhost:8080)
  PUNK_API_KEY    Bearer API key (optional)
  PUNK_COMPANY    Default company slug
  PUNK_TEAM       Default team slug
  PUNK_UNIT       Default unit slug
  PUNK_FUNCTION   Default function slug
  PUNK_USER       Default user provenance
  PUNK_SESSION_ID Default session ID
  PUNK_AGENT      Default agent name

Run "punk <command> --help" for command-specific flags.
`)
}

type commonFlags struct {
	url     string
	apiKey  string
	company string
	team    string
	unit    string
	fn      string
	user    string
	session string
	agent   string
}

func (a *App) bindCommonFlags(fs *flag.FlagSet, cf *commonFlags) {
	fs.StringVar(&cf.url, "url", "", "punkd base URL (default: PUNK_URL or http://localhost:8080)")
	fs.StringVar(&cf.apiKey, "api-key", "", "Bearer API key (default: PUNK_API_KEY)")
	fs.StringVar(&cf.company, "company", "", "Company slug (default: PUNK_COMPANY)")
	fs.StringVar(&cf.team, "team", "", "Team slug (default: PUNK_TEAM)")
	fs.StringVar(&cf.unit, "unit", "", "Unit slug (default: PUNK_UNIT)")
	fs.StringVar(&cf.fn, "function", "", "Function slug (default: PUNK_FUNCTION)")
	fs.StringVar(&cf.user, "user", "", "User provenance (default: PUNK_USER)")
	fs.StringVar(&cf.session, "session-id", "", "Session ID provenance (default: PUNK_SESSION_ID)")
	fs.StringVar(&cf.agent, "agent", "", "Agent provenance (default: PUNK_AGENT)")
}

// parseFlagsInterspersed parses flags anywhere in args (including after positional
// arguments) while respecting `--` as an explicit end-of-flags delimiter.
func parseFlagsInterspersed(fs *flag.FlagSet, args []string) error {
	var flagArgs, posArgs []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			posArgs = append(posArgs, args[i+1:]...)
			break
		}
		if len(arg) > 1 && arg[0] == '-' {
			flagArgs = append(flagArgs, arg)
			name := strings.TrimLeft(arg, "-")
			if name == "" || strings.Contains(name, "=") {
				continue
			}
			f := fs.Lookup(name)
			if f == nil {
				// Let fs.Parse report the unknown flag cleanly.
				continue
			}
			if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
				continue
			}
			if i+1 < len(args) {
				i++
				flagArgs = append(flagArgs, args[i])
			}
			continue
		}
		posArgs = append(posArgs, arg)
	}
	if len(posArgs) > 0 {
		flagArgs = append(flagArgs, "--")
		flagArgs = append(flagArgs, posArgs...)
	}
	return fs.Parse(flagArgs)
}

func requireNoPositionalArgs(fs *flag.FlagSet) error {
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument(s): %s", strings.Join(fs.Args(), " "))
	}
	return nil
}

func visitedFlags(fs *flag.FlagSet) map[string]bool {
	seen := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		seen[f.Name] = true
	})
	return seen
}

func (a *App) resolveClientAndContext(cf commonFlags) (*api.Client, config.MCPClientConfig, error) {
	envFn := func(key string) string {
		switch key {
		case "PUNK_URL":
			if strings.TrimSpace(cf.url) != "" {
				return cf.url
			}
		case "PUNK_API_KEY":
			if strings.TrimSpace(cf.apiKey) != "" {
				return cf.apiKey
			}
		}
		return a.Getenv(key)
	}
	cfg, err := config.ParseMCPClientConfig(envFn)
	if err != nil {
		return nil, config.MCPClientConfig{}, err
	}

	override := domain.CallerContext{
		CompanySlug:  strings.TrimSpace(cf.company),
		TeamSlug:     strings.TrimSpace(cf.team),
		UnitSlug:     strings.TrimSpace(cf.unit),
		FunctionSlug: strings.TrimSpace(cf.fn),
		User:         strings.TrimSpace(cf.user),
		SessionID:    strings.TrimSpace(cf.session),
		Agent:        strings.TrimSpace(cf.agent),
	}

	base := cfg.DefaultContext
	// Switching company via flag invalidates inherited org slugs from the previous company.
	if override.CompanySlug != "" && override.CompanySlug != base.CompanySlug {
		base.TeamSlug = ""
		base.UnitSlug = ""
		base.FunctionSlug = ""
	}
	// Overriding --team without --unit clears inherited PUNK_UNIT (team implies unit).
	if override.TeamSlug != "" && override.UnitSlug == "" {
		base.UnitSlug = ""
	}
	// Overriding --unit without --team clears inherited PUNK_TEAM to avoid team/unit conflicts.
	if override.UnitSlug != "" && override.TeamSlug == "" {
		base.TeamSlug = ""
	}

	cfg.DefaultContext = base.Merge(override)
	client := api.NewClient(cfg.ServerURL, cfg.APIKey, a.HTTPClient)
	return client, cfg, nil
}

func (a *App) newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	return fs
}

func (a *App) runDoctor(ctx context.Context, args []string) error {
	fs := a.newFlagSet("punk doctor")
	var cf commonFlags
	a.bindCommonFlags(fs, &cf)
	if err := parseFlagsInterspersed(fs, args); err != nil {
		return err
	}
	if err := requireNoPositionalArgs(fs); err != nil {
		return err
	}

	client, cfg, err := a.resolveClientAndContext(cf)
	if err != nil {
		return err
	}

	ok := true
	check := func(name string, checkErr error, detail, hint string) {
		if checkErr == nil {
			printText(a.Stdout, "[OK]   %-14s %s\n", name, detail)
			return
		}
		ok = false
		printText(a.Stdout, "[FAIL] %-14s %v\n", name, checkErr)
		if hint != "" {
			printText(a.Stdout, "       hint: %s\n", hint)
		}
	}

	healthErr := client.Health(ctx)
	check("healthz", healthErr, cfg.ServerURL+"/healthz reachable", "Verify punkd is running and PUNK_URL is correct")

	readyErr := client.Ready(ctx)
	check("readyz", readyErr, "storage backend ready", "Check punkd logs and DATABASE_URL connectivity")

	if cfg.DefaultContext.CompanySlug == "" {
		companies, authErr := client.ListCompanies(ctx)
		hint := "Verify punkd is reachable"
		if errors.Is(authErr, domain.ErrUnauthorized) {
			hint = "Set PUNK_API_KEY (or --api-key) to punkd's PUNK_API_KEY, or to a key from `punk keys create`"
		}
		detail := ""
		if authErr == nil {
			slugs := make([]string, 0, len(companies))
			for _, c := range companies {
				slugs = append(slugs, c.Slug)
			}
			if len(slugs) == 0 {
				detail = "authenticated (no companies seeded yet)"
			} else {
				detail = fmt.Sprintf("authenticated (%d company(ies): %s)", len(slugs), strings.Join(slugs, ", "))
			}
		}
		check("auth", authErr, detail, hint)
		printText(a.Stdout, "[WARN] %-14s PUNK_COMPANY is not set; skipping org context and search checks\n", "context")
	} else {
		org, orgErr := client.GetOrgHierarchy(ctx, cfg.DefaultContext.CompanySlug)
		hint := "Seed your org with `punk org apply -f org.yaml` or check PUNK_API_KEY"
		if errors.Is(orgErr, domain.ErrUnauthorized) {
			hint = "Set PUNK_API_KEY (or --api-key) to punkd's PUNK_API_KEY, or to a key from `punk keys create`"
		}
		detail := ""
		if orgErr == nil {
			detail = fmt.Sprintf("company=%s (%d units, %d teams, %d functions)", org.Company.Slug, len(org.Units), len(org.Teams), len(org.Functions))
		}
		check("org", orgErr, detail, hint)

		if orgErr == nil {
			var resolvedUnit string
			if cfg.DefaultContext.TeamSlug != "" {
				found := false
				for _, t := range org.Teams {
					if t.Slug == cfg.DefaultContext.TeamSlug {
						found = true
						resolvedUnit = t.UnitSlug
						break
					}
				}
				if found {
					check("team", nil, fmt.Sprintf("%s (unit=%s)", cfg.DefaultContext.TeamSlug, resolvedUnit), "")
				} else {
					check("team", fmt.Errorf("team %q not found in company %q", cfg.DefaultContext.TeamSlug, org.Company.Slug), "", "Add the team via `punk org apply` or update PUNK_TEAM")
				}
			}
			if cfg.DefaultContext.UnitSlug != "" {
				found := false
				for _, u := range org.Units {
					if u.Slug == cfg.DefaultContext.UnitSlug {
						found = true
						break
					}
				}
				switch {
				case !found:
					check("unit", fmt.Errorf("unit %q not found in company %q", cfg.DefaultContext.UnitSlug, org.Company.Slug), "", "Update PUNK_UNIT or omit it (team implies unit)")
				case resolvedUnit != "" && resolvedUnit != cfg.DefaultContext.UnitSlug:
					check("unit", fmt.Errorf("unit %q disagrees with team %q (unit %q)", cfg.DefaultContext.UnitSlug, cfg.DefaultContext.TeamSlug, resolvedUnit), "", "Unset PUNK_UNIT; it is derived automatically from PUNK_TEAM")
				default:
					check("unit", nil, cfg.DefaultContext.UnitSlug, "")
				}
			}
			if cfg.DefaultContext.FunctionSlug != "" {
				found := false
				for _, fn := range org.Functions {
					if fn.Slug == cfg.DefaultContext.FunctionSlug {
						found = true
						break
					}
				}
				if found {
					check("function", nil, cfg.DefaultContext.FunctionSlug, "")
				} else {
					check("function", fmt.Errorf("function %q not found in company %q", cfg.DefaultContext.FunctionSlug, org.Company.Slug), "", "Add the function via `punk org apply` or update PUNK_FUNCTION")
				}
			}

			// Any search embeds its query, and this one reads only company facts.
			_, embErr := client.SearchFacts(ctx, domain.SearchFactsInput{
				Context: domain.CallerContext{CompanySlug: org.Company.Slug},
				Scopes:  []domain.ScopeType{domain.ScopeCompany},
				Query:   "punk doctor",
				Limit:   1,
			})
			check("search", embErr, "embedding provider answers", "Check punkd's log and its EMBEDDING_* settings; with Ollama, check that it runs and has the model")
		}
	}

	if !ok {
		return errors.New("one or more doctor checks failed")
	}
	return nil
}

func (a *App) runInit(args []string) error {
	fs := a.newFlagSet("punk init")
	var cf commonFlags
	a.bindCommonFlags(fs, &cf)
	clientKind := fs.String("client", "cursor", "Target MCP client: claude, cursor, vscode, codex, http, or json")
	command := fs.String("command", "punk-mcp", "Path or name of the punk-mcp binary")
	name := fs.String("name", "punk-records", "MCP server name in client config")
	includeAPIKey := fs.Bool("include-api-key", false, "Embed the literal PUNK_API_KEY value in generated output (avoid committing secrets)")
	if err := parseFlagsInterspersed(fs, args); err != nil {
		return err
	}
	if err := requireNoPositionalArgs(fs); err != nil {
		return err
	}

	serverName := strings.TrimSpace(*name)
	if serverName == "" {
		return errors.New("--name must not be empty")
	}
	cmdBin := strings.TrimSpace(*command)
	if cmdBin == "" {
		return errors.New("--command must not be empty")
	}

	_, cfg, err := a.resolveClientAndContext(cf)
	if err != nil {
		return err
	}

	kind := strings.ToLower(strings.TrimSpace(*clientKind))
	envMap := map[string]string{
		"PUNK_URL": cfg.ServerURL,
	}
	if cfg.APIKey != "" {
		switch {
		case *includeAPIKey:
			envMap["PUNK_API_KEY"] = cfg.APIKey
			_, _ = fmt.Fprintln(a.Stderr, "warning: output includes literal PUNK_API_KEY; do not commit this file to version control")
		case kind == "vscode":
			envMap["PUNK_API_KEY"] = "${input:punkApiKey}"
		case kind == "claude":
			envMap["PUNK_API_KEY"] = "$PUNK_API_KEY"
		default:
			envMap["PUNK_API_KEY"] = "<set PUNK_API_KEY or pass --include-api-key>"
		}
	}
	if cfg.DefaultContext.CompanySlug != "" {
		envMap["PUNK_COMPANY"] = cfg.DefaultContext.CompanySlug
	}
	if cfg.DefaultContext.TeamSlug != "" {
		envMap["PUNK_TEAM"] = cfg.DefaultContext.TeamSlug
	}
	if cfg.DefaultContext.UnitSlug != "" {
		envMap["PUNK_UNIT"] = cfg.DefaultContext.UnitSlug
	}
	if cfg.DefaultContext.FunctionSlug != "" {
		envMap["PUNK_FUNCTION"] = cfg.DefaultContext.FunctionSlug
	}
	if cfg.DefaultContext.User != "" {
		envMap["PUNK_USER"] = cfg.DefaultContext.User
	}
	if cfg.DefaultContext.SessionID != "" {
		envMap["PUNK_SESSION_ID"] = cfg.DefaultContext.SessionID
	}
	if cfg.DefaultContext.Agent != "" {
		envMap["PUNK_AGENT"] = cfg.DefaultContext.Agent
	}

	switch kind {
	case "cursor", "antigravity", "json":
		doc := map[string]any{
			"mcpServers": map[string]any{
				serverName: map[string]any{
					"command": cmdBin,
					"env":     envMap,
				},
			},
		}
		return writeIndentedJSON(a.Stdout, doc)
	case "vscode":
		doc := map[string]any{
			"servers": map[string]any{
				serverName: map[string]any{
					"type":    "stdio",
					"command": cmdBin,
					"env":     envMap,
				},
			},
		}
		if cfg.APIKey != "" && !*includeAPIKey {
			doc["inputs"] = []map[string]any{
				{
					"id":          "punkApiKey",
					"type":        "promptString",
					"description": "Punk Records API key",
					"password":    true,
				},
			}
		}
		return writeIndentedJSON(a.Stdout, doc)
	case "claude":
		var b strings.Builder
		fmt.Fprintf(&b, "claude mcp add %s", shellQuote(serverName))
		for _, k := range orderedEnvKeys(envMap) {
			if k == "PUNK_API_KEY" && !*includeAPIKey {
				fmt.Fprintf(&b, " \\\n  -e \"PUNK_API_KEY=$PUNK_API_KEY\"")
				continue
			}
			fmt.Fprintf(&b, " \\\n  -e %s", shellQuote(k+"="+envMap[k]))
		}
		fmt.Fprintf(&b, " \\\n  -- %s\n", shellQuote(cmdBin))
		_, err := io.WriteString(a.Stdout, b.String())
		return err
	case "codex":
		tomlKey := formatTOMLKey(serverName)
		var b strings.Builder
		fmt.Fprintf(&b, "[mcp_servers.%s]\n", tomlKey)
		fmt.Fprintf(&b, "command = %q\n\n", cmdBin)
		fmt.Fprintf(&b, "[mcp_servers.%s.env]\n", tomlKey)
		for _, k := range orderedEnvKeys(envMap) {
			fmt.Fprintf(&b, "%s = %q\n", k, envMap[k])
		}
		_, err := io.WriteString(a.Stdout, b.String())
		return err
	case "http":
		headers := map[string]string{}
		if cfg.APIKey != "" {
			if *includeAPIKey {
				headers["Authorization"] = "Bearer " + cfg.APIKey
			} else {
				headers["Authorization"] = "Bearer <set PUNK_API_KEY or pass --include-api-key>"
			}
		}
		if cfg.DefaultContext.CompanySlug != "" {
			headers["X-Punk-Company"] = cfg.DefaultContext.CompanySlug
		}
		if cfg.DefaultContext.TeamSlug != "" {
			headers["X-Punk-Team"] = cfg.DefaultContext.TeamSlug
		}
		if cfg.DefaultContext.UnitSlug != "" {
			headers["X-Punk-Unit"] = cfg.DefaultContext.UnitSlug
		}
		if cfg.DefaultContext.FunctionSlug != "" {
			headers["X-Punk-Function"] = cfg.DefaultContext.FunctionSlug
		}
		if cfg.DefaultContext.User != "" {
			headers["X-Punk-User"] = cfg.DefaultContext.User
		}
		if cfg.DefaultContext.SessionID != "" {
			headers["X-Punk-Session-ID"] = cfg.DefaultContext.SessionID
		}
		if cfg.DefaultContext.Agent != "" {
			headers["X-Punk-Agent"] = cfg.DefaultContext.Agent
		}
		entry := map[string]any{
			"type": "http",
			"url":  cfg.ServerURL + "/mcp",
		}
		if len(headers) > 0 {
			entry["headers"] = headers
		}
		doc := map[string]any{
			"mcpServers": map[string]any{
				serverName: entry,
			},
		}
		return writeIndentedJSON(a.Stdout, doc)
	default:
		return fmt.Errorf("unknown --client %q (supported: claude, cursor, vscode, codex, http, json)", *clientKind)
	}
}

func formatTOMLKey(k string) string {
	for i := 0; i < len(k); i++ {
		c := k[i]
		bare := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-'
		if !bare {
			return strconv.Quote(k)
		}
	}
	return k
}

func orderedEnvKeys(m map[string]string) []string {
	order := []string{
		"PUNK_URL",
		"PUNK_API_KEY",
		"PUNK_COMPANY",
		"PUNK_TEAM",
		"PUNK_UNIT",
		"PUNK_FUNCTION",
		"PUNK_USER",
		"PUNK_SESSION_ID",
		"PUNK_AGENT",
	}
	var out []string
	for _, k := range order {
		if _, ok := m[k]; ok {
			out = append(out, k)
		}
	}
	return out
}

func isShellSafe(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
		c == '_' || c == '-' || c == '.' || c == '/' || c == ':' || c == '='
}

func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	for i := 0; i < len(s); i++ {
		if !isShellSafe(s[i]) {
			return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
		}
	}
	return s
}

func writeIndentedJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func readInputFile(path string, stdin io.Reader) ([]byte, error) {
	if path == "-" {
		return io.ReadAll(stdin)
	}
	return os.ReadFile(path)
}
