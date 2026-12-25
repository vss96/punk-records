package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/vss96/punk-records/internal/domain"
)

// How a source compares with a local checkout (ADR-0017).
const (
	sourceUnchanged   = "unchanged"
	sourceChanged     = "changed"
	sourceMissing     = "missing"
	sourceNoBaseline  = "no baseline"
	sourceNotCompared = "not compared"
)

// sourceCheck is the outcome of comparing one source.
type sourceCheck struct {
	Source domain.Source `json:"source"`
	Result string        `json:"result"`
	// Baseline is the earlier commit: the last verified one, else the cited one.
	Baseline string `json:"baseline,omitempty"`
	// ComparedWith is the commit that stands for now, and ComparedDate its date.
	ComparedWith string `json:"compared_with,omitempty"`
	ComparedDate string `json:"compared_date,omitempty"`
	Reason       string `json:"reason,omitempty"`
}

func (a *App) runVerify(ctx context.Context, args []string) error {
	fs := a.newFlagSet("punk verify")
	var cf commonFlags
	a.bindCommonFlags(fs, &cf)
	confirm := fs.Bool("confirm", false, "Record that you checked the fact and it still holds")
	ref := fs.String("ref", "", "What to compare with (default: the remote's default branch, as last fetched)")
	dirs := []string{"."}
	fs.Func("repo-dir", "Another local checkout to look in, besides the current directory (repeatable)", func(dir string) error {
		if strings.TrimSpace(dir) == "" {
			return errors.New("directory is empty")
		}
		dirs = append(dirs, dir)
		return nil
	})
	jsonOut := fs.Bool("json", false, "Output result as JSON")
	if err := parseFlagsInterspersed(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("fact UUID is required: punk verify [flags] <fact-id>")
	}
	id, err := uuid.Parse(strings.TrimSpace(fs.Arg(0)))
	if err != nil {
		return fmt.Errorf("invalid fact UUID: %w", err)
	}
	client, cfg, err := a.resolveClientAndContext(cf)
	if err != nil {
		return err
	}
	fact, err := client.GetFact(ctx, cfg.DefaultContext, id)
	if err != nil {
		return err
	}
	checks, commits, err := checkSources(ctx, *fact, append(dirs[1:], dirs[0]), strings.TrimSpace(*ref))
	if err != nil {
		return err
	}
	if !*jsonOut {
		a.printChecks(*fact, checks)
	}

	verified := false
	var confirmErr error
	if *confirm {
		for _, c := range checks {
			if c.Result == sourceMissing {
				confirmErr = fmt.Errorf("not verified: %s no longer exists; supersede or archive the fact instead", sourceLabel(c.Source))
				break
			}
		}
		if confirmErr == nil {
			var updated *domain.Fact
			updated, confirmErr = client.VerifyFact(ctx, id, domain.VerifyFactInput{Context: cfg.DefaultContext, Commits: commits})
			if confirmErr == nil {
				fact, verified = updated, true
			}
		}
	}
	if *jsonOut {
		out := map[string]any{"fact": fact, "sources": checks, "verified": verified}
		return errors.Join(writeIndentedJSON(a.Stdout, out), confirmErr)
	}
	if verified {
		printText(a.Stdout, "Verified fact %s\n", id)
	} else if !*confirm {
		printText(a.Stdout, "Nothing recorded. If you checked the fact and it still holds, run this again with --confirm.\n")
	}
	return confirmErr
}

// checkSources compares each file source of f with a checkout found in dirs. It
// also returns the commit it compared with for each repository it found.
func checkSources(ctx context.Context, f domain.Fact, dirs []string, ref string) ([]sourceCheck, map[string]string, error) {
	type found struct {
		co  *checkout
		err error
	}
	checkouts := map[string]found{}
	commits := map[string]string{}
	checks := make([]sourceCheck, 0, len(f.Sources))
	for _, src := range f.Sources {
		if !src.IsFile() {
			checks = append(checks, sourceCheck{Source: src, Result: sourceNotCompared, Reason: "open the URL to check it"})
			continue
		}
		at, ok := checkouts[src.Repo]
		if !ok {
			at.co, at.err = findCheckout(ctx, dirs, src.Repo, ref)
			checkouts[src.Repo] = at
		}
		if at.err != nil {
			checks = append(checks, sourceCheck{Source: src, Result: sourceNotCompared, Reason: at.err.Error()})
			continue
		}
		commits[src.Repo] = at.co.commit
		checks = append(checks, at.co.compare(ctx, src, f.LastVerifiedCommits[src.Repo]))
	}
	// Don't claim a commit for a repository with a file that wasn't compared.
	for _, c := range checks {
		if c.Result == sourceNotCompared {
			delete(commits, c.Source.Repo)
		}
	}
	return checks, commits, ctx.Err()
}

// compare checks src against c. lastVerified, if any, is the baseline instead
// of the cited commit. A partial clone may have a commit but not its files,
// which leaves nothing to compare with; that is a normal outcome.
func (c *checkout) compare(ctx context.Context, src domain.Source, lastVerified string) sourceCheck {
	check := sourceCheck{Source: src, Baseline: src.Commit, ComparedWith: c.commit, ComparedDate: c.date}
	if lastVerified != "" {
		check.Baseline = lastVerified
	}
	now, err := c.dir.object(ctx, c.commit, src.Path)
	if err != nil {
		return sourceCheck{Source: src, Result: sourceNotCompared, Reason: fmt.Sprintf("can't read commit %s in the checkout: %v", shortCommit(c.commit), err)}
	}
	if now == "" {
		check.Result = sourceMissing
		return check
	}
	if _, err := c.dir.commit(ctx, check.Baseline); err != nil {
		check.Result, check.Reason = sourceNoBaseline, "the checkout doesn't have commit "+shortCommit(check.Baseline)
		return check
	}
	before, err := c.dir.object(ctx, check.Baseline, src.Path)
	if err != nil {
		check.Result, check.Reason = sourceNoBaseline, fmt.Sprintf("can't read commit %s in the checkout: %v", shortCommit(check.Baseline), err)
		return check
	}
	switch before {
	case "":
		check.Result, check.Reason = sourceNoBaseline, "the file isn't in commit "+shortCommit(check.Baseline)
	case now:
		check.Result = sourceUnchanged
	default:
		check.Result = sourceChanged
	}
	return check
}

func (a *App) printChecks(f domain.Fact, checks []sourceCheck) {
	printText(a.Stdout, "[%s:%s] %s\n   id=%s", f.Scope.Type(), f.ScopeSlug, f.Content, f.ID)
	if f.Status != domain.StatusActive {
		printText(a.Stdout, " status=%s", f.Status)
	}
	_, _ = fmt.Fprintln(a.Stdout)
	a.printProvenance(f)
	if len(checks) == 0 {
		_, _ = fmt.Fprintln(a.Stdout, "The fact cites no sources; check it another way.")
	}
	for _, c := range checks {
		printText(a.Stdout, "- %s: %s", c.Result, sourceLabel(c.Source))
		if c.ComparedWith != "" {
			printText(a.Stdout, "\n   %s -> %s (%s)", shortCommit(c.Baseline), shortCommit(c.ComparedWith), c.ComparedDate)
		}
		if c.Reason != "" {
			printText(a.Stdout, "\n   %s", c.Reason)
		}
		_, _ = fmt.Fprintln(a.Stdout)
	}
}
