package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/vss96/punk-records/internal/domain"
	"go.yaml.in/yaml/v3"
)

const maxTTLHours = 876000

func (a *App) runSearch(ctx context.Context, args []string) error {
	fs := a.newFlagSet("punk search")
	var cf commonFlags
	a.bindCommonFlags(fs, &cf)
	teamOnly := fs.Bool("team-only", false, "Restrict search strictly to the caller's team")
	scopesRaw := fs.String("scopes", "", "Comma-separated scopes to search (team,unit,function,company)")
	tagsRaw := fs.String("tags", "", "Comma-separated required tags")
	limit := fs.Int("limit", 10, "Maximum number of results")
	minSim := fs.Float64("min-similarity", 0, "Minimum cosine similarity threshold in [0, 1]")
	jsonOut := fs.Bool("json", false, "Output results as JSON")
	if err := parseFlagsInterspersed(fs, args); err != nil {
		return err
	}
	query := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if query == "" {
		return errors.New("search query is required: punk search [flags] <query>")
	}

	client, cfg, err := a.resolveClientAndContext(cf)
	if err != nil {
		return err
	}

	var scopes []domain.ScopeType
	for _, s := range splitCSV(*scopesRaw) {
		scopes = append(scopes, domain.ScopeType(s))
	}
	seen := visitedFlags(fs)
	var minSimPtr *float64
	if seen["min-similarity"] {
		v := *minSim
		minSimPtr = &v
	}

	results, err := client.SearchFacts(ctx, domain.SearchFactsInput{
		Context:       cfg.DefaultContext,
		Query:         query,
		Scopes:        scopes,
		TeamOnly:      *teamOnly,
		Tags:          splitCSV(*tagsRaw),
		Limit:         *limit,
		MinSimilarity: minSimPtr,
	})
	if err != nil {
		return err
	}

	if *jsonOut {
		return writeIndentedJSON(a.Stdout, map[string]any{"results": results})
	}
	if len(results) == 0 {
		_, _ = fmt.Fprintln(a.Stdout, "No matching facts found.")
		return nil
	}
	for i, r := range results {
		printText(a.Stdout, "%d. [%s:%s | score=%.3f sim=%.3f] %s\n   id=%s",
			i+1, r.Fact.Scope.Type(), r.Fact.ScopeSlug, r.FinalScore, r.Similarity, r.Fact.Content, r.Fact.ID)
		if len(r.Fact.Tags) > 0 {
			printText(a.Stdout, " tags=%s", strings.Join(r.Fact.Tags, ","))
		}
		_, _ = fmt.Fprintln(a.Stdout)
		a.printProvenance(r.Fact)
	}
	return nil
}

func (a *App) runStore(ctx context.Context, args []string) error {
	fs := a.newFlagSet("punk store")
	var cf commonFlags
	a.bindCommonFlags(fs, &cf)
	scopeType := fs.String("scope", "", "Target scope: team (default), unit, function, or company")
	summary := fs.String("summary", "", "Optional short summary")
	tagsRaw := fs.String("tags", "", "Comma-separated tags")
	confidence := fs.Float64("confidence", 0, "Confidence score in (0, 1] (default 1.0)")
	ttlHours := fs.Int("ttl-hours", 0, "Optional TTL in hours (1 to 876000)")
	dedupMode := fs.String("dedup", "", "Near-duplicate mode: allow (default), skip, or supersede")
	supersedes := fs.String("supersedes", "", "Optional UUID of an active fact in the same scope superseded by this one")
	var sources []domain.Source
	fs.Func("source", "Evidence for the fact: a URL, or host/repo:path@commit with a full commit ID (repeatable)", func(raw string) error {
		src, err := parseSourceFlag(raw)
		if err == nil {
			sources = append(sources, src)
		}
		return err
	})
	jsonOut := fs.Bool("json", false, "Output result as JSON")
	if err := parseFlagsInterspersed(fs, args); err != nil {
		return err
	}
	content := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if content == "" {
		return errors.New("fact content is required: punk store [flags] <content>")
	}

	var supersedesID *uuid.UUID
	if strings.TrimSpace(*supersedes) != "" {
		parsed, err := uuid.Parse(strings.TrimSpace(*supersedes))
		if err != nil {
			return fmt.Errorf("invalid --supersedes UUID: %w", err)
		}
		supersedesID = &parsed
	}
	seen := visitedFlags(fs)
	var ttlPtr *int
	if seen["ttl-hours"] {
		v := *ttlHours
		ttlPtr = &v
	}

	client, cfg, err := a.resolveClientAndContext(cf)
	if err != nil {
		return err
	}

	res, err := client.StoreFact(ctx, domain.StoreFactInput{
		Context:          cfg.DefaultContext,
		ScopeType:        domain.ScopeType(strings.TrimSpace(*scopeType)),
		Content:          content,
		Summary:          *summary,
		Tags:             splitCSV(*tagsRaw),
		Sources:          sources,
		Confidence:       float32(*confidence),
		TTLHours:         ttlPtr,
		SupersedesFactID: supersedesID,
		DedupMode:        domain.DedupMode(strings.TrimSpace(*dedupMode)),
	})
	if err != nil {
		return err
	}

	if *jsonOut {
		return writeIndentedJSON(a.Stdout, res)
	}
	proposed := res.Fact.Status == domain.StatusProposed
	if res.Deduplicated && proposed {
		printText(a.Stdout, "Not stored: nearly the same fact already waits for review: %s [%s:%s]: %s\n",
			res.Fact.ID, res.Fact.Scope.Type(), res.Fact.ScopeSlug, res.Fact.Content)
		return nil
	}
	if res.Deduplicated {
		printText(a.Stdout, "Deduplicated against %s [%s:%s]: %s\n",
			res.Fact.ID, res.Fact.Scope.Type(), res.Fact.ScopeSlug, res.Fact.Content)
		return nil
	}
	verb, advice := "Stored", "; archive any that is redundant or outdated"
	if proposed {
		verb, advice = "Proposed", ""
	}
	printText(a.Stdout, "%s %s [%s:%s]: %s",
		verb, res.Fact.ID, res.Fact.Scope.Type(), res.Fact.ScopeSlug, res.Fact.Content)
	if res.SupersededID != nil {
		printText(a.Stdout, " (superseded %s)", *res.SupersededID)
	}
	if res.Fact.Supersedes != nil {
		printText(a.Stdout, " (to supersede %s)", *res.Fact.Supersedes)
	}
	_, _ = fmt.Fprintln(a.Stdout)
	if proposed {
		_, _ = fmt.Fprintln(a.Stdout, "It waits for a maintainer's review (punk review), and searches leave it out until then.")
	}
	if dups := res.NearDuplicates(); len(dups) > 0 {
		printText(a.Stdout, "Closest near-duplicates in this scope, active when checked%s:\n", advice)
		for _, d := range dups {
			printText(a.Stdout, "- [sim=%.3f] %s\n   id=%s\n", d.Similarity, d.Fact.Content, d.Fact.ID)
			a.printProvenance(d.Fact)
		}
	}
	return nil
}

// ambiguousSource matches https://host/repo:path@commit, which is also a valid
// URL of a page. A short commit matches too.
var ambiguousSource = regexp.MustCompile(`^https?://[^/?#]+/[^:?#]+:.+@[0-9a-fA-F]{7,64}$`)

// parseSourceFlag parses a --source value. It only splits it; punkd checks the parts.
func parseSourceFlag(raw string) (domain.Source, error) {
	raw = strings.TrimSpace(raw)
	// Sources can't be changed after the store, so don't guess.
	if ambiguousSource.MatchString(raw) {
		return domain.Source{}, errors.New(`could be a file or a URL: for a file, start with the host, such as github.com/acme/app:internal/db.go@<full commit ID>; for a URL, write the last "@" as "%40"`)
	}
	if strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") {
		return domain.Source{URL: raw}, nil
	}
	repo, rest, ok := strings.Cut(raw, ":")
	at := strings.LastIndex(rest, "@") // a path may hold "@", a commit can't
	if !ok || at < 0 {
		return domain.Source{}, errors.New("want a URL or host/repo:path@commit, such as github.com/acme/app:internal/db.go@<full commit ID>")
	}
	return domain.Source{Repo: repo, Path: rest[:at], Commit: rest[at+1:]}, nil
}

func (a *App) runList(ctx context.Context, args []string) error {
	fs := a.newFlagSet("punk list")
	var cf commonFlags
	a.bindCommonFlags(fs, &cf)
	scopeType := fs.String("scope", "", "Scope to list: team (default), unit, function, or company")
	tag := fs.String("tag", "", "Optional tag filter")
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

	facts, err := client.ListFacts(ctx, domain.ListFactsInput{
		Context:   cfg.DefaultContext,
		ScopeType: domain.ScopeType(strings.TrimSpace(*scopeType)),
		Tag:       strings.TrimSpace(*tag),
		Limit:     *limit,
		Offset:    *offset,
	})
	if err != nil {
		return err
	}

	if *jsonOut {
		return writeIndentedJSON(a.Stdout, map[string]any{"facts": facts})
	}
	if len(facts) == 0 {
		_, _ = fmt.Fprintln(a.Stdout, "No active facts found.")
		return nil
	}
	for i, f := range facts {
		printText(a.Stdout, "%d. [%s:%s] %s\n   id=%s",
			i+1, f.Scope.Type(), f.ScopeSlug, f.Content, f.ID)
		if len(f.Tags) > 0 {
			printText(a.Stdout, " tags=%s", strings.Join(f.Tags, ","))
		}
		_, _ = fmt.Fprintln(a.Stdout)
		a.printProvenance(f)
	}
	return nil
}

func (a *App) runGet(ctx context.Context, args []string) error {
	fs := a.newFlagSet("punk get")
	var cf commonFlags
	a.bindCommonFlags(fs, &cf)
	jsonOut := fs.Bool("json", false, "Output the fact as JSON")
	if err := parseFlagsInterspersed(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("fact UUID is required: punk get [flags] <fact-id>")
	}
	id, err := uuid.Parse(strings.TrimSpace(fs.Arg(0)))
	if err != nil {
		return fmt.Errorf("invalid fact UUID: %w", err)
	}

	client, cfg, err := a.resolveClientAndContext(cf)
	if err != nil {
		return err
	}
	f, err := client.GetFact(ctx, cfg.DefaultContext, id)
	if err != nil {
		return err
	}
	if *jsonOut {
		return writeIndentedJSON(a.Stdout, f)
	}

	printText(a.Stdout, "[%s:%s | %s] %s\n   id=%s", f.Scope.Type(), f.ScopeSlug, f.Status, f.Content, f.ID)
	if len(f.Tags) > 0 {
		printText(a.Stdout, " tags=%s", strings.Join(f.Tags, ","))
	}
	_, _ = fmt.Fprintln(a.Stdout)
	a.printProvenance(*f)
	if f.Summary != "" {
		printText(a.Stdout, "   summary: %s\n", f.Summary)
	}
	if f.SupersededBy != nil {
		printText(a.Stdout, "   superseded by %s\n", *f.SupersededBy)
	}
	if f.Supersedes != nil {
		label := "superseded"
		switch f.Status {
		case domain.StatusProposed:
			label = "proposed to supersede"
		case domain.StatusArchived: // rejected, or approved and archived later
			label = "was proposed to supersede"
		}
		printText(a.Stdout, "   %s %s\n", label, *f.Supersedes)
	}
	if len(f.Sources) > 1 { // the line above names only the first
		for _, s := range f.Sources {
			printText(a.Stdout, "   source: %s\n", sourceLabel(s))
		}
	}
	return nil
}

func (a *App) runArchive(ctx context.Context, args []string) error {
	fs := a.newFlagSet("punk archive")
	var cf commonFlags
	a.bindCommonFlags(fs, &cf)
	jsonOut := fs.Bool("json", false, "Output result as JSON")
	if err := parseFlagsInterspersed(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("fact UUID is required: punk archive [flags] <fact-id>")
	}
	id, err := uuid.Parse(strings.TrimSpace(fs.Arg(0)))
	if err != nil {
		return fmt.Errorf("invalid fact UUID: %w", err)
	}

	client, cfg, err := a.resolveClientAndContext(cf)
	if err != nil {
		return err
	}
	if err := client.ArchiveFact(ctx, cfg.DefaultContext, id); err != nil {
		return err
	}
	if *jsonOut {
		return writeIndentedJSON(a.Stdout, map[string]string{"id": id.String(), "status": "archived"})
	}
	printText(a.Stdout, "Archived fact %s\n", id)
	return nil
}

// portableFact is the portable JSONL/YAML record format used by `punk export` and `punk import`.
type portableFact struct {
	Company   string         `json:"company,omitempty" yaml:"company,omitempty"`
	ScopeType string         `json:"scope_type,omitempty" yaml:"scope_type,omitempty"`
	ScopeSlug string         `json:"scope_slug,omitempty" yaml:"scope_slug,omitempty"`
	Team      string         `json:"team,omitempty" yaml:"team,omitempty"`
	Unit      string         `json:"unit,omitempty" yaml:"unit,omitempty"`
	Function  string         `json:"function,omitempty" yaml:"function,omitempty"`
	Content   string         `json:"content" yaml:"content"`
	Summary   string         `json:"summary,omitempty" yaml:"summary,omitempty"`
	Tags      []string       `json:"tags,omitempty" yaml:"tags,omitempty"`
	Metadata  map[string]any `json:"metadata,omitempty" yaml:"metadata,omitempty"`
	// Verification isn't carried: an import is a new write, not a check.
	Sources         []domain.Source `json:"sources,omitempty" yaml:"sources,omitempty"`
	Confidence      float32         `json:"confidence,omitempty" yaml:"confidence,omitempty"`
	TTLHours        *int            `json:"ttl_hours,omitempty" yaml:"ttl_hours,omitempty"`
	CreatedBy       string          `json:"created_by,omitempty" yaml:"created_by,omitempty"`
	SourceAgent     string          `json:"source_agent,omitempty" yaml:"source_agent,omitempty"`
	SourceSessionID string          `json:"source_session_id,omitempty" yaml:"source_session_id,omitempty"`
}

func (a *App) runExport(ctx context.Context, args []string) error {
	fs := a.newFlagSet("punk export")
	var cf commonFlags
	a.bindCommonFlags(fs, &cf)
	scopeType := fs.String("scope", "", "Single scope to export: team (default), unit, function, or company")
	allScopes := fs.Bool("all-scopes", false, "Export active facts across every scope in the company")
	tag := fs.String("tag", "", "Optional tag filter")
	output := fs.String("output", "", "Output file path (defaults to stdout)")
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
	if cfg.DefaultContext.CompanySlug == "" {
		return errors.New("company slug is required (set --company or PUNK_COMPANY)")
	}

	var queries []domain.ListFactsInput
	if *allScopes {
		org, err := client.GetOrgHierarchy(ctx, cfg.DefaultContext.CompanySlug)
		if err != nil {
			return err
		}
		queries = append(queries, domain.ListFactsInput{
			Context:   domain.CallerContext{CompanySlug: org.Company.Slug},
			ScopeType: domain.ScopeCompany,
			Tag:       strings.TrimSpace(*tag),
		})
		for _, u := range org.Units {
			queries = append(queries, domain.ListFactsInput{
				Context:   domain.CallerContext{CompanySlug: org.Company.Slug, UnitSlug: u.Slug},
				ScopeType: domain.ScopeUnit,
				Tag:       strings.TrimSpace(*tag),
			})
		}
		for _, t := range org.Teams {
			queries = append(queries, domain.ListFactsInput{
				Context:   domain.CallerContext{CompanySlug: org.Company.Slug, TeamSlug: t.Slug},
				ScopeType: domain.ScopeTeam,
				Tag:       strings.TrimSpace(*tag),
			})
		}
		for _, fn := range org.Functions {
			queries = append(queries, domain.ListFactsInput{
				Context:   domain.CallerContext{CompanySlug: org.Company.Slug, FunctionSlug: fn.Slug},
				ScopeType: domain.ScopeFunction,
				Tag:       strings.TrimSpace(*tag),
			})
		}
	} else {
		queries = append(queries, domain.ListFactsInput{
			Context:   cfg.DefaultContext,
			ScopeType: domain.ScopeType(strings.TrimSpace(*scopeType)),
			Tag:       strings.TrimSpace(*tag),
		})
	}

	outPath := strings.TrimSpace(*output)
	outW := a.Stdout
	var tmpFile *os.File
	var tmpPath string
	if outPath != "" {
		dir := filepath.Dir(outPath)
		f, err := os.CreateTemp(dir, ".punk-export-*.tmp")
		if err != nil {
			return err
		}
		tmpFile = f
		tmpPath = f.Name()
		defer func() {
			if tmpPath != "" {
				_ = os.Remove(tmpPath)
			}
		}()
		outW = f
	}

	now := time.Now().UTC()
	enc := json.NewEncoder(outW)
	const pageSize = 200
	exported := 0
	for _, q := range queries {
		for offset := 0; ; offset += pageSize {
			q.Limit = pageSize
			q.Offset = offset
			page, err := client.ListFacts(ctx, q)
			if err != nil {
				if tmpFile != nil {
					_ = tmpFile.Close()
				}
				return err
			}
			for _, f := range page {
				var ttlHours *int
				if f.ExpiresAt != nil {
					if rem := f.ExpiresAt.Sub(now); rem > 0 {
						h := int(math.Ceil(rem.Hours()))
						if h < 1 {
							h = 1
						}
						if h > maxTTLHours {
							h = maxTTLHours
						}
						ttlHours = &h
					}
				}
				rec := portableFact{
					Company:         cfg.DefaultContext.CompanySlug,
					ScopeType:       string(f.Scope.Type()),
					ScopeSlug:       f.ScopeSlug,
					Content:         f.Content,
					Summary:         f.Summary,
					Tags:            f.Tags,
					Metadata:        f.Metadata,
					Sources:         f.Sources,
					Confidence:      float32(f.Confidence),
					TTLHours:        ttlHours,
					CreatedBy:       f.CreatedBy,
					SourceAgent:     f.SourceAgent,
					SourceSessionID: f.SourceSessionID,
				}
				if err := enc.Encode(rec); err != nil {
					if tmpFile != nil {
						_ = tmpFile.Close()
					}
					return err
				}
				exported++
			}
			if len(page) < pageSize {
				break
			}
		}
	}

	if tmpFile != nil {
		if err := tmpFile.Close(); err != nil {
			return fmt.Errorf("close export file: %w", err)
		}
		if err := os.Rename(tmpPath, outPath); err != nil {
			return fmt.Errorf("write export file %s: %w", outPath, err)
		}
		tmpPath = ""
		printText(a.Stdout, "Exported %d fact(s) to %s\n", exported, outPath)
	}
	return nil
}

func (a *App) runImport(ctx context.Context, args []string) error {
	fs := a.newFlagSet("punk import")
	var cf commonFlags
	a.bindCommonFlags(fs, &cf)
	filePath := fs.String("f", "", "Path to JSONL, JSON, or YAML facts file (or - for stdin)")
	dedupMode := fs.String("dedup", "skip", "Near-duplicate mode: skip (default), allow, or supersede")
	dryRun := fs.Bool("dry-run", false, "Parse and validate facts without storing")
	allowCrossCompany := fs.Bool("allow-cross-company", false, "Allow facts for companies other than the one set by --company or PUNK_COMPANY")
	jsonOut := fs.Bool("json", false, "Output summary as JSON")
	if err := parseFlagsInterspersed(fs, args); err != nil {
		return err
	}
	if err := requireNoPositionalArgs(fs); err != nil {
		return err
	}
	if strings.TrimSpace(*filePath) == "" {
		return errors.New("-f <file> is required (use - to read from stdin)")
	}
	dedup, err := domain.ParseDedupMode(*dedupMode)
	if err != nil {
		return err
	}

	raw, err := readInputFile(*filePath, a.Stdin)
	if err != nil {
		return fmt.Errorf("read %s: %w", *filePath, err)
	}
	records, err := parsePortableFacts(raw)
	if err != nil {
		return err
	}

	client, cfg, err := a.resolveClientAndContext(cf)
	if err != nil {
		return err
	}

	// Errors give a fact's position, never its content, which may hold a secret.
	inputs := make([]domain.StoreFactInput, len(records))
	operatorCompany := cfg.DefaultContext.CompanySlug
	var companies []string // in file order
	for i, rec := range records {
		in := recordToStoreInput(rec, cfg.DefaultContext, dedup)
		if err := validateStoreInput(in); err != nil {
			return fmt.Errorf("fact #%d: %w", i+1, err)
		}
		// Slugs match exactly, as they do in the stores; both are already trimmed.
		company := in.Context.CompanySlug
		if operatorCompany != "" && company != operatorCompany && !*allowCrossCompany {
			return fmt.Errorf("fact #%d: company %q is not %q, the company set by --company or PUNK_COMPANY; pass --allow-cross-company to import it anyway",
				i+1, company, operatorCompany)
		}
		if !slices.Contains(companies, company) {
			companies = append(companies, company)
		}
		inputs[i] = in
	}

	type importSummary struct {
		Total        int `json:"total"`
		Stored       int `json:"stored"`
		Deduplicated int `json:"deduplicated"`
		Superseded   int `json:"superseded"`
		Proposed     int `json:"proposed"` // wait for review, and not counted as stored
	}
	summary := importSummary{Total: len(inputs)}

	if *dryRun {
		if *jsonOut {
			return writeIndentedJSON(a.Stdout, summary)
		}
		printText(a.Stdout, "Valid import file (dry-run): %d fact(s); companies: %s\n", summary.Total, strings.Join(companies, ", "))
		return nil
	}

	for start := 0; start < len(inputs); {
		n := importBatchLen(inputs[start:])
		results, err := client.StoreFacts(ctx, inputs[start:start+n])
		if err != nil {
			var failed *domain.BatchError
			if errors.As(err, &failed) {
				return fmt.Errorf("fact #%d: %w", start+failed.Index+1, failed.Err)
			}
			return fmt.Errorf("facts #%d to #%d: %w", start+1, start+n, err)
		}
		for _, res := range results {
			switch {
			case res.Deduplicated:
				summary.Deduplicated++
			case res.Status == domain.StatusProposed:
				summary.Proposed++
			default:
				summary.Stored++
				if res.SupersededID != nil {
					summary.Superseded++
				}
			}
		}
		start += n
		if start < len(inputs) && showProgress(start-n, start) {
			printText(a.Stderr, "%d of %d facts done\n", start, len(inputs))
		}
	}

	if *jsonOut {
		return writeIndentedJSON(a.Stdout, summary)
	}
	printText(a.Stdout, "Imported %d fact(s): %d stored, %d deduplicated, %d superseded; companies: %s\n",
		summary.Total, summary.Stored, summary.Deduplicated, summary.Superseded, strings.Join(companies, ", "))
	if summary.Proposed > 0 {
		printText(a.Stdout, "%d more fact(s) wait for a maintainer's review (punk review)\n", summary.Proposed)
	}
	return nil
}

// importBatchBytes keeps a batch well under punkd's 2 MiB request limit.
const importBatchBytes = 1 << 20

// showProgress reports whether a long run that went from prev to done facts
// should say so: about every 100 facts.
func showProgress(prev, done int) bool { return prev/100 != done/100 }

// importBatchLen is how many of inputs, at least one, go in the next request.
func importBatchLen(inputs []domain.StoreFactInput) int {
	size := 0
	for i, in := range inputs {
		b, err := json.Marshal(in)
		if err != nil {
			return max(i, 1) // the request reports it
		}
		size += len(b)
		if i > 0 && (i == domain.DefaultBatchFacts || size > importBatchBytes) {
			return i
		}
	}
	return len(inputs)
}

func validateStoreInput(in domain.StoreFactInput) error {
	if strings.TrimSpace(in.Content) == "" {
		return errors.New("content is required")
	}
	if strings.TrimSpace(in.Context.CompanySlug) == "" {
		return errors.New("company slug is required (set company in record, --company, or PUNK_COMPANY)")
	}
	var st domain.ScopeType
	if in.ScopeType != "" {
		parsed, err := domain.ParseScopeType(string(in.ScopeType))
		if err != nil {
			return err
		}
		st = parsed
	}
	if _, err := domain.ParseConfidence(in.Confidence); err != nil {
		return err
	}
	if in.TTLHours != nil && (*in.TTLHours < 1 || *in.TTLHours > maxTTLHours) {
		return fmt.Errorf("ttl_hours must be between 1 and %d, got %d", maxTTLHours, *in.TTLHours)
	}
	switch st {
	case "", domain.ScopeTeam:
		if strings.TrimSpace(in.Context.TeamSlug) == "" {
			return errors.New("team scope requires team or scope_slug (or PUNK_TEAM)")
		}
	case domain.ScopeUnit:
		if strings.TrimSpace(in.Context.UnitSlug) == "" && strings.TrimSpace(in.Context.TeamSlug) == "" {
			return errors.New("unit scope requires unit, scope_slug, or team")
		}
	case domain.ScopeFunction:
		if strings.TrimSpace(in.Context.FunctionSlug) == "" {
			return errors.New("function scope requires function or scope_slug (or PUNK_FUNCTION)")
		}
	case domain.ScopeCompany:
	}
	// punkd checks this too; checking here keeps the secret on this machine and
	// stops a bad file before any of its facts are stored.
	if err := in.RejectSecrets(); err != nil {
		return err
	}
	_, err := domain.ParseSources(in.Sources)
	return err
}

// recordToStoreInput fills the gaps in rec from the operator's defaults. The
// record's own company and provenance win, so the caller must check the company.
func recordToStoreInput(rec portableFact, defaults domain.CallerContext, dedup domain.DedupMode) domain.StoreFactInput {
	scopeType := domain.ScopeType(strings.TrimSpace(rec.ScopeType))
	recCompany := strings.TrimSpace(rec.Company)
	recTeam := strings.TrimSpace(rec.Team)
	recUnit := strings.TrimSpace(rec.Unit)
	recFunc := strings.TrimSpace(rec.Function)

	if slug := strings.TrimSpace(rec.ScopeSlug); slug != "" {
		switch scopeType {
		case domain.ScopeTeam, "":
			if recTeam == "" {
				recTeam = slug
			}
		case domain.ScopeUnit:
			if recUnit == "" {
				recUnit = slug
			}
		case domain.ScopeFunction:
			if recFunc == "" {
				recFunc = slug
			}
		case domain.ScopeCompany:
			if recCompany == "" {
				recCompany = slug
			}
		}
	}

	company := recCompany
	if company == "" {
		company = defaults.CompanySlug
	}
	sameCompany := company == defaults.CompanySlug

	// Build a clean caller context containing only the company, the org slug(s)
	// relevant to this record's target scope, and provenance, so unrelated
	// shell env defaults (like PUNK_UNIT or another company's PUNK_TEAM) never collide.
	caller := domain.CallerContext{
		CompanySlug: company,
		User:        firstNonEmpty(strings.TrimSpace(rec.CreatedBy), defaults.User),
		Agent:       firstNonEmpty(strings.TrimSpace(rec.SourceAgent), defaults.Agent),
		SessionID:   firstNonEmpty(strings.TrimSpace(rec.SourceSessionID), defaults.SessionID),
	}

	switch scopeType {
	case "", domain.ScopeTeam:
		caller.TeamSlug = recTeam
		if caller.TeamSlug == "" && sameCompany {
			caller.TeamSlug = defaults.TeamSlug
		}
		if recUnit != "" {
			caller.UnitSlug = recUnit
		}
	case domain.ScopeUnit:
		caller.UnitSlug = recUnit
		caller.TeamSlug = recTeam
		if caller.UnitSlug == "" && caller.TeamSlug == "" && sameCompany {
			caller.UnitSlug = defaults.UnitSlug
			caller.TeamSlug = defaults.TeamSlug
		}
	case domain.ScopeFunction:
		caller.FunctionSlug = recFunc
		if caller.FunctionSlug == "" && sameCompany {
			caller.FunctionSlug = defaults.FunctionSlug
		}
	case domain.ScopeCompany:
		// Company scope requires only CompanySlug.
	default:
		// Preserve explicit record slugs; invalid scopeType is rejected by validation.
		caller.TeamSlug = recTeam
		caller.UnitSlug = recUnit
		caller.FunctionSlug = recFunc
	}

	return domain.StoreFactInput{
		Context:    caller,
		ScopeType:  scopeType,
		Content:    rec.Content,
		Summary:    rec.Summary,
		Tags:       rec.Tags,
		Metadata:   rec.Metadata,
		Sources:    rec.Sources,
		Confidence: rec.Confidence,
		TTLHours:   rec.TTLHours,
		DedupMode:  dedup,
	}
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// parsePortableFacts parses JSONL (one JSON object per line, with optional leading `#`
// comments), a JSON array, a single JSON object, a `{facts: [...]}` JSON/YAML wrapper,
// or a YAML list. Unknown fields are rejected in every format.
func parsePortableFacts(raw []byte) ([]portableFact, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, errors.New("facts input is empty")
	}

	firstLine := firstNonCommentLine(raw)
	if firstLine == "" {
		return nil, errors.New("no facts found in input")
	}

	// JSON array: [...]
	if firstLine[0] == '[' {
		var list []portableFact
		if err := decodeStrictJSON(raw, &list); err != nil {
			return nil, fmt.Errorf("parse JSON array: %w", err)
		}
		return validatePortableFacts(list)
	}

	// JSON object(s): single JSON object, {"facts": [...]}, or JSONL (with optional # comments).
	if firstLine[0] == '{' {
		trimmed := bytes.TrimSpace(raw)
		if trimmed[0] == '{' {
			// Try single JSON document first (handles pretty-printed single object and {"facts": [...]}).
			var probe map[string]json.RawMessage
			if err := decodeStrictJSON(trimmed, &probe); err == nil {
				if _, hasFacts := probe["facts"]; hasFacts {
					var wrapper struct {
						Facts []portableFact `json:"facts"`
					}
					if err := decodeStrictJSON(trimmed, &wrapper); err != nil {
						return nil, fmt.Errorf("parse JSON facts wrapper: %w", err)
					}
					return validatePortableFacts(wrapper.Facts)
				}
				var single portableFact
				if err := decodeStrictJSON(trimmed, &single); err != nil {
					return nil, fmt.Errorf("parse JSON fact: %w", err)
				}
				return validatePortableFacts([]portableFact{single})
			}
		}

		// Parse as JSONL (skipping blank and # comment lines).
		var list []portableFact
		scanner := bufio.NewScanner(bytes.NewReader(raw))
		scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		lineNo := 0
		for scanner.Scan() {
			lineNo++
			line := strings.TrimSpace(scanner.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			var rec portableFact
			if err := decodeStrictJSON([]byte(line), &rec); err != nil {
				return nil, fmt.Errorf("parse JSONL line %d: %w", lineNo, err)
			}
			list = append(list, rec)
		}
		if err := scanner.Err(); err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		return validatePortableFacts(list)
	}

	// YAML: either a sequence of facts or a mapping {facts: [...]}.
	var root yaml.Node
	if err := yaml.Unmarshal(raw, &root); err != nil {
		return nil, fmt.Errorf("parse YAML facts: %w", err)
	}
	if len(root.Content) == 0 {
		return nil, errors.New("no facts found in input")
	}
	switch root.Content[0].Kind {
	case yaml.MappingNode:
		var wrapper struct {
			Facts []portableFact `yaml:"facts"`
		}
		if err := decodeStrictYAML(raw, &wrapper); err != nil {
			return nil, fmt.Errorf("parse YAML facts wrapper: %w", err)
		}
		return validatePortableFacts(wrapper.Facts)
	case yaml.SequenceNode:
		var list []portableFact
		if err := decodeStrictYAML(raw, &list); err != nil {
			return nil, fmt.Errorf("parse YAML facts: %w", err)
		}
		return validatePortableFacts(list)
	default:
		return nil, errors.New("unsupported facts document: expected JSONL, JSON array, or YAML list/mapping")
	}
}

func firstNonCommentLine(raw []byte) string {
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		return line
	}
	return ""
}

func decodeStrictJSON(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("unexpected trailing JSON data")
	}
	return nil
}

func decodeStrictYAML(raw []byte, dst any) error {
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("facts file must contain a single YAML document")
	}
	return nil
}

func validatePortableFacts(list []portableFact) ([]portableFact, error) {
	if len(list) == 0 {
		return nil, errors.New("no facts found in input")
	}
	for i, f := range list {
		if strings.TrimSpace(f.Content) == "" {
			return nil, fmt.Errorf("fact #%d has empty content", i+1)
		}
	}
	return list, nil
}

func splitCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	return out
}
