package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/vss96/punk-records/internal/orgsync"
	"go.yaml.in/yaml/v3"
)

func (a *App) runOrg(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		_, _ = fmt.Fprint(a.Stdout, `Manage organization hierarchy.

Usage:
  punk org apply -f <org.yaml|org.json|-> [--dry-run]
  punk org show [--company <slug>] [--format text|yaml|json]
`)
		return nil
	}

	switch args[0] {
	case "apply":
		return a.runOrgApply(ctx, args[1:])
	case "show":
		return a.runOrgShow(ctx, args[1:])
	default:
		return fmt.Errorf("unknown org subcommand %q (supported: apply, show)", args[0])
	}
}

func (a *App) runOrgApply(ctx context.Context, args []string) error {
	fs := a.newFlagSet("punk org apply")
	var cf commonFlags
	a.bindCommonFlags(fs, &cf)
	filePath := fs.String("f", "", "Path to YAML/JSON org manifest (or - for stdin)")
	dryRun := fs.Bool("dry-run", false, "Validate manifest and print summary without applying")
	jsonOut := fs.Bool("json", false, "Output result as JSON")
	if err := parseFlagsInterspersed(fs, args); err != nil {
		return err
	}
	if err := requireNoPositionalArgs(fs); err != nil {
		return err
	}
	if strings.TrimSpace(*filePath) == "" {
		return errors.New("-f <file> is required (use - to read from stdin)")
	}

	raw, err := readInputFile(*filePath, a.Stdin)
	if err != nil {
		return fmt.Errorf("read %s: %w", *filePath, err)
	}
	spec, err := orgsync.Parse(raw)
	if err != nil {
		return err
	}

	teamCount := len(spec.Teams)
	for _, u := range spec.Units {
		teamCount += len(u.Teams)
	}
	if *dryRun {
		summary := orgsync.ApplySummary{
			Company:   spec.Company.Slug,
			Units:     len(spec.Units),
			Teams:     teamCount,
			Functions: len(spec.Functions),
		}
		if *jsonOut {
			return writeIndentedJSON(a.Stdout, summary)
		}
		_, _ = fmt.Fprintf(a.Stdout, "Valid manifest (dry-run): company=%s units=%d teams=%d functions=%d\n",
			summary.Company, summary.Units, summary.Teams, summary.Functions)
		return nil
	}

	client, _, err := a.resolveClientAndContext(cf)
	if err != nil {
		return err
	}
	summary, err := orgsync.Apply(ctx, client, spec)
	if err != nil {
		return err
	}
	if *jsonOut {
		return writeIndentedJSON(a.Stdout, summary)
	}
	_, _ = fmt.Fprintf(a.Stdout, "Applied org %q: %d unit(s), %d team(s), %d function(s)\n",
		summary.Company, summary.Units, summary.Teams, summary.Functions)
	return nil
}

func (a *App) runOrgShow(ctx context.Context, args []string) error {
	fs := a.newFlagSet("punk org show")
	var cf commonFlags
	a.bindCommonFlags(fs, &cf)
	format := fs.String("format", "text", "Output format: text, yaml, or json")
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
	company := cfg.DefaultContext.CompanySlug
	if company == "" {
		return errors.New("company slug is required (set --company or PUNK_COMPANY)")
	}

	h, err := client.GetOrgHierarchy(ctx, company)
	if err != nil {
		return err
	}

	switch strings.ToLower(strings.TrimSpace(*format)) {
	case "json":
		return writeIndentedJSON(a.Stdout, h)
	case "yaml":
		spec := orgsync.FromHierarchy(h)
		enc := yaml.NewEncoder(a.Stdout)
		enc.SetIndent(2)
		if err := enc.Encode(spec); err != nil {
			_ = enc.Close()
			return err
		}
		return enc.Close()
	case "text":
		_, _ = fmt.Fprintf(a.Stdout, "%s (%s)\n", h.Company.Name, h.Company.Slug)
		teamsByUnit := make(map[string][]string)
		for _, t := range h.Teams {
			teamsByUnit[t.UnitSlug] = append(teamsByUnit[t.UnitSlug], fmt.Sprintf("%s (%s)", t.Slug, t.Name))
		}
		_, _ = fmt.Fprintf(a.Stdout, "Units (%d):\n", len(h.Units))
		for _, u := range h.Units {
			_, _ = fmt.Fprintf(a.Stdout, "  - %s (%s)\n", u.Slug, u.Name)
			for _, t := range teamsByUnit[u.Slug] {
				_, _ = fmt.Fprintf(a.Stdout, "      • team %s\n", t)
			}
		}
		_, _ = fmt.Fprintf(a.Stdout, "Functions (%d):\n", len(h.Functions))
		for _, fn := range h.Functions {
			_, _ = fmt.Fprintf(a.Stdout, "  - %s (%s)\n", fn.Slug, fn.Name)
		}
		return nil
	default:
		return fmt.Errorf("unknown --format %q (supported: text, yaml, json)", *format)
	}
}
