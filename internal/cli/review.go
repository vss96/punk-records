package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/vss96/punk-records/internal/domain"
)

func (a *App) runReview(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		_, _ = fmt.Fprint(a.Stdout, `Review the unit, function, and company facts that member keys proposed.

Usage:
  punk review list [--limit <n>] [--offset <n>] [--json]
  punk review approve <fact-id> [--json]
  punk review reject <fact-id> [--json]

Searches leave a proposed fact out until it is approved. Any key can list them;
approving and rejecting need a maintainer or admin key.
`)
		return nil
	}
	switch args[0] {
	case "list":
		return a.runReviewList(ctx, args[1:])
	case "approve", "reject":
		return a.runReviewDecide(ctx, args[0], args[1:])
	default:
		return fmt.Errorf("unknown review subcommand %q (supported: list, approve, reject)", args[0])
	}
}

func (a *App) runReviewList(ctx context.Context, args []string) error {
	fs := a.newFlagSet("punk review list")
	var cf commonFlags
	a.bindCommonFlags(fs, &cf)
	limit := fs.Int("limit", 50, "Maximum number of facts")
	offset := fs.Int("offset", 0, "Pagination offset")
	jsonOut := fs.Bool("json", false, "Output results as JSON")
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
	facts, err := client.ListProposals(ctx, domain.ListProposalsInput{Context: cfg.DefaultContext, Limit: *limit, Offset: *offset})
	if err != nil {
		return err
	}
	if *jsonOut {
		return writeIndentedJSON(a.Stdout, map[string]any{"facts": facts})
	}
	if len(facts) == 0 {
		_, _ = fmt.Fprintln(a.Stdout, "No facts wait for review.")
		return nil
	}
	for i, f := range facts {
		printText(a.Stdout, "%d. [%s:%s] %s\n   id=%s", i+1, f.Scope.Type(), f.ScopeSlug, f.Content, f.ID)
		if len(f.Tags) > 0 {
			printText(a.Stdout, " tags=%s", strings.Join(f.Tags, ","))
		}
		_, _ = fmt.Fprintln(a.Stdout)
		a.printProvenance(f)
		if err := a.printReviewDetails(f); err != nil {
			return err
		}
		if f.Supersedes == nil {
			continue
		}
		// The reviewer decides on this one too, so show what it says.
		old, err := client.GetFact(ctx, cfg.DefaultContext, *f.Supersedes)
		if err != nil {
			return err
		}
		retired := ""
		if old.Status != domain.StatusActive {
			retired = fmt.Sprintf(" (already %s, so this can't be approved)", old.Status)
		}
		printText(a.Stdout, "   replaces %s%s: %s\n", old.ID, retired, old.Content)
	}
	return nil
}

func (a *App) runReviewDecide(ctx context.Context, decision string, args []string) error {
	fs := a.newFlagSet("punk review " + decision)
	var cf commonFlags
	a.bindCommonFlags(fs, &cf)
	jsonOut := fs.Bool("json", false, "Output the fact as JSON")
	if err := parseFlagsInterspersed(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("fact UUID is required: punk review " + decision + " [flags] <fact-id>")
	}
	id, err := uuid.Parse(strings.TrimSpace(fs.Arg(0)))
	if err != nil {
		return fmt.Errorf("invalid fact UUID: %w", err)
	}
	client, cfg, err := a.resolveClientAndContext(cf)
	if err != nil {
		return err
	}
	decide, done := client.ApproveFact, "Approved"
	if decision == "reject" {
		decide, done = client.RejectFact, "Rejected"
	}
	fact, err := decide(ctx, cfg.DefaultContext, id)
	if err != nil {
		return err
	}
	if *jsonOut {
		return writeIndentedJSON(a.Stdout, fact)
	}
	printText(a.Stdout, "%s %s [%s:%s]: %s", done, fact.ID, fact.Scope.Type(), fact.ScopeSlug, fact.Content)
	if fact.Status == domain.StatusActive && fact.Supersedes != nil {
		printText(a.Stdout, " (superseded %s)", *fact.Supersedes)
	}
	_, _ = fmt.Fprintln(a.Stdout)
	return a.printReviewDetails(*fact)
}

// printReviewDetails prints the rest of what agents get to read of f. Other
// listings leave it out, but a reviewer lets all of it through.
func (a *App) printReviewDetails(f domain.Fact) error {
	if f.Summary != "" {
		printText(a.Stdout, "   summary: %s\n", f.Summary)
	}
	if len(f.Metadata) > 0 {
		raw, err := json.Marshal(f.Metadata)
		if err != nil {
			return fmt.Errorf("fact %s metadata: %w", f.ID, err)
		}
		printText(a.Stdout, "   metadata: %s\n", string(raw))
	}
	for _, s := range f.Sources {
		label := s.URL
		if s.IsFile() {
			label = s.Repo + ":" + s.Path + "@" + s.Commit
		}
		printText(a.Stdout, "   source: %s\n", label)
	}
	if f.SourceSessionID != "" {
		printText(a.Stdout, "   session: %s\n", f.SourceSessionID)
	}
	return nil
}
