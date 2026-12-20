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
	case "search":
		err = a.runSearch(ctx, args[1:])
	case "store":
		err = a.runStore(ctx, args[1:])
	case "list":
		err = a.runList(ctx, args[1:])
	case "archive":
		err = a.runArchive(ctx, args[1:])
	case "export":
		err = a.runExport(ctx, args[1:])
	case "import":
		err = a.runImport(ctx, args[1:])
	default:
		_, _ = fmt.Fprintf(a.Stderr, "unknown command %q\n\n", args[0])
		a.printRootUsage(a.Stderr)
		return 2
	}

	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		_, _ = fmt.Fprintf(a.Stderr, "error: %v\n", err)
		return 1
	}
	return 0
}

func (a *App) printRootUsage(w io.Writer) {
	_, _ = fmt.Fprint(w, `punk — CLI for Punk Records

Usage:
  punk <command> [flags]

Commands:
  doctor      Verify punkd connectivity, auth, and org context
  init        Generate MCP client config for Claude Code, Cursor, VS Code, Codex, or HTTP
  org         Manage org hierarchy (apply, show)
  search      Search facts using weighted upward cascade
  store       Store a new fact
  list        List active facts in a scope
  archive     Archive a fact by UUID
  export      Export active facts to JSONL
  import      Import facts from JSONL, JSON, or YAML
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
	cfg.DefaultContext = cfg.DefaultContext.Merge(domain.CallerContext{
		CompanySlug:  strings.TrimSpace(cf.company),
		TeamSlug:     strings.TrimSpace(cf.team),
		UnitSlug:     strings.TrimSpace(cf.unit),
		FunctionSlug: strings.TrimSpace(cf.fn),
		User:         strings.TrimSpace(cf.user),
		SessionID:    strings.TrimSpace(cf.session),
		Agent:        strings.TrimSpace(cf.agent),
	})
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
	if err := fs.Parse(args); err != nil {
		return err
	}

	client, cfg, err := a.resolveClientAndContext(cf)
	if err != nil {
		return err
	}

	ok := true
	check := func(name string, checkErr error, detail, hint string) {
		if checkErr == nil {
			_, _ = fmt.Fprintf(a.Stdout, "[OK]   %-14s %s\n", name, detail)
			return
		}
		ok = false
		_, _ = fmt.Fprintf(a.Stdout, "[FAIL] %-14s %v\n", name, checkErr)
		if hint != "" {
			_, _ = fmt.Fprintf(a.Stdout, "       hint: %s\n", hint)
		}
	}

	healthErr := client.Health(ctx)
	check("healthz", healthErr, cfg.ServerURL+"/healthz reachable", "Verify punkd is running and PUNK_URL is correct")

	readyErr := client.Ready(ctx)
	check("readyz", readyErr, "storage backend ready", "Check punkd logs and DATABASE_URL connectivity")

	if cfg.DefaultContext.CompanySlug == "" {
		_, _ = fmt.Fprintf(a.Stdout, "[WARN] %-14s PUNK_COMPANY is not set; skipping org context check\n", "context")
	} else {
		org, orgErr := client.GetOrgHierarchy(ctx, cfg.DefaultContext.CompanySlug)
		hint := "Seed your org with `punk org apply -f org.yaml` or check PUNK_API_KEY"
		if errors.Is(orgErr, domain.ErrUnauthorized) {
			hint = "Set PUNK_API_KEY (or --api-key) matching punkd's PUNK_API_KEY"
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
	if err := fs.Parse(args); err != nil {
		return err
	}

	_, cfg, err := a.resolveClientAndContext(cf)
	if err != nil {
		return err
	}

	envMap := map[string]string{
		"PUNK_URL": cfg.ServerURL,
	}
	if cfg.APIKey != "" {
		envMap["PUNK_API_KEY"] = cfg.APIKey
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

	switch strings.ToLower(strings.TrimSpace(*clientKind)) {
	case "cursor", "antigravity", "json":
		doc := map[string]any{
			"mcpServers": map[string]any{
				*name: map[string]any{
					"command": *command,
					"env":     envMap,
				},
			},
		}
		return writeIndentedJSON(a.Stdout, doc)
	case "vscode":
		doc := map[string]any{
			"servers": map[string]any{
				*name: map[string]any{
					"type":    "stdio",
					"command": *command,
					"env":     envMap,
				},
			},
		}
		return writeIndentedJSON(a.Stdout, doc)
	case "claude":
		var b strings.Builder
		fmt.Fprintf(&b, "claude mcp add %s", shellQuote(*name))
		for _, k := range orderedEnvKeys(envMap) {
			fmt.Fprintf(&b, " \\\n  -e %s", shellQuote(k+"="+envMap[k]))
		}
		fmt.Fprintf(&b, " \\\n  -- %s\n", shellQuote(*command))
		_, err := io.WriteString(a.Stdout, b.String())
		return err
	case "codex":
		var b strings.Builder
		fmt.Fprintf(&b, "[mcp_servers.%s]\n", *name)
		fmt.Fprintf(&b, "command = %q\n\n", *command)
		fmt.Fprintf(&b, "[mcp_servers.%s.env]\n", *name)
		for _, k := range orderedEnvKeys(envMap) {
			fmt.Fprintf(&b, "%s = %q\n", k, envMap[k])
		}
		_, err := io.WriteString(a.Stdout, b.String())
		return err
	case "http":
		headers := map[string]string{}
		if cfg.APIKey != "" {
			headers["Authorization"] = "Bearer " + cfg.APIKey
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
				*name: entry,
			},
		}
		return writeIndentedJSON(a.Stdout, doc)
	default:
		return fmt.Errorf("unknown --client %q (supported: claude, cursor, vscode, codex, http, json)", *clientKind)
	}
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

func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	safe := true
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '_' || c == '-' || c == '.' || c == '/' || c == ':' || c == '=') {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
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
