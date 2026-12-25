package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/vss96/punk-records/internal/domain"
)

func (a *App) runReembed(ctx context.Context, args []string) error {
	fs := a.newFlagSet("punk reembed")
	var cf commonFlags
	a.bindCommonFlags(fs, &cf)
	dryRun := fs.Bool("dry-run", false, "Only count the facts that need it")
	jsonOut := fs.Bool("json", false, "Output totals as JSON")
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

	companies := []string{cfg.DefaultContext.CompanySlug}
	if companies[0] == "" {
		all, err := client.ListCompanies(ctx)
		if err != nil {
			return err
		}
		companies = nil
		for _, c := range all {
			companies = append(companies, c.Slug)
		}
	}

	type companyTotal struct {
		Company string `json:"company"`
		domain.ReembedResult
	}
	totals := []companyTotal{}
	for _, company := range companies {
		total := companyTotal{Company: company}
		for {
			res, err := client.ReembedFacts(ctx, domain.ReembedInput{Context: domain.CallerContext{CompanySlug: company}, DryRun: *dryRun})
			if err != nil {
				return fmt.Errorf("company %s, after %d fact(s): %w", company, total.Reembedded, err)
			}
			done := total.Reembedded + res.Reembedded
			total.ReembedResult = *res
			total.Reembedded = done
			if *dryRun || res.Remaining == 0 {
				break
			}
			if res.Reembedded == 0 {
				return errors.New("punkd re-embedded nothing, though facts remain")
			}
			if showProgress(done-res.Reembedded, done) {
				printText(a.Stderr, "%s: %d done, %d left\n", company, done, res.Remaining)
			}
		}
		totals = append(totals, total)
	}

	if *jsonOut {
		return writeIndentedJSON(a.Stdout, map[string]any{"companies": totals})
	}
	for _, t := range totals {
		if *dryRun {
			printText(a.Stdout, "%s: %d fact(s) to re-embed with %s (%d dimensions)\n", t.Company, t.Remaining, t.Model, t.Dimensions)
		} else {
			printText(a.Stdout, "%s: re-embedded %d fact(s) with %s (%d dimensions)\n", t.Company, t.Reembedded, t.Model, t.Dimensions)
		}
	}
	return nil
}
