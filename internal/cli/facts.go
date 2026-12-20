package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/google/uuid"
	"github.com/vss96/punk-records/internal/api"
	"github.com/vss96/punk-records/internal/domain"
	"go.yaml.in/yaml/v3"
)

func (a *App) runSearch(ctx context.Context, args []string) error {
	fs := a.newFlagSet("punk search")
	var cf commonFlags
	a.bindCommonFlags(fs, &cf)
	teamOnly := fs.Bool("team-only", false, "Restrict search strictly to the caller's team")
	scopesRaw := fs.String("scopes", "", "Comma-separated scopes to search (team,unit,function,company)")
	tagsRaw := fs.String("tags", "", "Comma-separated required tags")
	limit := fs.Int("limit", 10, "Maximum number of results")
	minSim := fs.Float64("min-similarity", -1, "Minimum cosine similarity threshold in [0, 1]")
	jsonOut := fs.Bool("json", false, "Output results as JSON")
	if err := fs.Parse(args); err != nil {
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
	var minSimPtr *float64
	if *minSim >= 0 {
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
		_, _ = fmt.Fprintf(a.Stdout, "%d. [%s:%s | score=%.3f sim=%.3f] %s\n   id=%s",
			i+1, r.Fact.Scope.Type(), r.Fact.ScopeSlug, r.FinalScore, r.Similarity, r.Fact.Content, r.Fact.ID)
		if len(r.Fact.Tags) > 0 {
			_, _ = fmt.Fprintf(a.Stdout, " tags=%s", strings.Join(r.Fact.Tags, ","))
		}
		_, _ = fmt.Fprintln(a.Stdout)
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
	ttlHours := fs.Int("ttl-hours", 0, "Optional TTL in hours")
	dedupMode := fs.String("dedup", "", "Near-duplicate mode: allow (default), skip, or supersede")
	supersedes := fs.String("supersedes", "", "Optional UUID of an active fact superseded by this one")
	jsonOut := fs.Bool("json", false, "Output result as JSON")
	if err := fs.Parse(args); err != nil {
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
	var ttlPtr *int
	if *ttlHours > 0 {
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
	if res.Deduplicated {
		_, _ = fmt.Fprintf(a.Stdout, "Deduplicated against %s [%s:%s]: %s\n",
			res.Fact.ID, res.Fact.Scope.Type(), res.Fact.ScopeSlug, res.Fact.Content)
		return nil
	}
	_, _ = fmt.Fprintf(a.Stdout, "Stored %s [%s:%s]: %s",
		res.Fact.ID, res.Fact.Scope.Type(), res.Fact.ScopeSlug, res.Fact.Content)
	if res.SupersededID != nil {
		_, _ = fmt.Fprintf(a.Stdout, " (superseded %s)", *res.SupersededID)
	}
	_, _ = fmt.Fprintln(a.Stdout)
	return nil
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
	if err := fs.Parse(args); err != nil {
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
		_, _ = fmt.Fprintf(a.Stdout, "%d. [%s:%s] %s\n   id=%s",
			i+1, f.Scope.Type(), f.ScopeSlug, f.Content, f.ID)
		if len(f.Tags) > 0 {
			_, _ = fmt.Fprintf(a.Stdout, " tags=%s", strings.Join(f.Tags, ","))
		}
		_, _ = fmt.Fprintln(a.Stdout)
	}
	return nil
}

func (a *App) runArchive(ctx context.Context, args []string) error {
	fs := a.newFlagSet("punk archive")
	var cf commonFlags
	a.bindCommonFlags(fs, &cf)
	jsonOut := fs.Bool("json", false, "Output result as JSON")
	if err := fs.Parse(args); err != nil {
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
	_, _ = fmt.Fprintf(a.Stdout, "Archived fact %s\n", id)
	return nil
}

// portableFact is the portable JSONL/YAML record format used by `punk export` and `punk import`.
type portableFact struct {
	Company         string         `json:"company,omitempty" yaml:"company,omitempty"`
	ScopeType       string         `json:"scope_type,omitempty" yaml:"scope_type,omitempty"`
	ScopeSlug       string         `json:"scope_slug,omitempty" yaml:"scope_slug,omitempty"`
	Team            string         `json:"team,omitempty" yaml:"team,omitempty"`
	Unit            string         `json:"unit,omitempty" yaml:"unit,omitempty"`
	Function        string         `json:"function,omitempty" yaml:"function,omitempty"`
	Content         string         `json:"content" yaml:"content"`
	Summary         string         `json:"summary,omitempty" yaml:"summary,omitempty"`
	Tags            []string       `json:"tags,omitempty" yaml:"tags,omitempty"`
	Metadata        map[string]any `json:"metadata,omitempty" yaml:"metadata,omitempty"`
	Confidence      float32        `json:"confidence,omitempty" yaml:"confidence,omitempty"`
	TTLHours        *int           `json:"ttl_hours,omitempty" yaml:"ttl_hours,omitempty"`
	CreatedBy       string         `json:"created_by,omitempty" yaml:"created_by,omitempty"`
	SourceAgent     string         `json:"source_agent,omitempty" yaml:"source_agent,omitempty"`
	SourceSessionID string         `json:"source_session_id,omitempty" yaml:"source_session_id,omitempty"`
}

func (a *App) runExport(ctx context.Context, args []string) error {
	fs := a.newFlagSet("punk export")
	var cf commonFlags
	a.bindCommonFlags(fs, &cf)
	scopeType := fs.String("scope", "", "Single scope to export: team (default), unit, function, or company")
	allScopes := fs.Bool("all-scopes", false, "Export active facts across every scope in the company")
	tag := fs.String("tag", "", "Optional tag filter")
	output := fs.String("output", "", "Output file path (defaults to stdout)")
	if err := fs.Parse(args); err != nil {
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

	outW := a.Stdout
	if strings.TrimSpace(*output) != "" {
		f, err := os.Create(*output)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		outW = f
	}

	enc := json.NewEncoder(outW)
	const pageSize = 200
	exported := 0
	for _, q := range queries {
		for offset := 0; ; offset += pageSize {
			q.Limit = pageSize
			q.Offset = offset
			page, err := client.ListFacts(ctx, q)
			if err != nil {
				return err
			}
			for _, f := range page {
				rec := portableFact{
					Company:         cfg.DefaultContext.CompanySlug,
					ScopeType:       string(f.Scope.Type()),
					ScopeSlug:       f.ScopeSlug,
					Content:         f.Content,
					Summary:         f.Summary,
					Tags:            f.Tags,
					Metadata:        f.Metadata,
					Confidence:      float32(f.Confidence),
					CreatedBy:       f.CreatedBy,
					SourceAgent:     f.SourceAgent,
					SourceSessionID: f.SourceSessionID,
				}
				if err := enc.Encode(rec); err != nil {
					return err
				}
				exported++
			}
			if len(page) < pageSize {
				break
			}
		}
	}
	if strings.TrimSpace(*output) != "" {
		_, _ = fmt.Fprintf(a.Stdout, "Exported %d fact(s) to %s\n", exported, *output)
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
	jsonOut := fs.Bool("json", false, "Output summary as JSON")
	if err := fs.Parse(args); err != nil {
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

	type importSummary struct {
		Total        int `json:"total"`
		Stored       int `json:"stored"`
		Deduplicated int `json:"deduplicated"`
		Superseded   int `json:"superseded"`
	}
	summary := importSummary{Total: len(records)}

	if *dryRun {
		if *jsonOut {
			return writeIndentedJSON(a.Stdout, summary)
		}
		_, _ = fmt.Fprintf(a.Stdout, "Valid import file (dry-run): %d fact(s)\n", summary.Total)
		return nil
	}

	for i, rec := range records {
		input := recordToStoreInput(rec, cfg.DefaultContext, dedup)
		res, err := storeImportedFact(ctx, client, input)
		if err != nil {
			return fmt.Errorf("fact #%d (%q): %w", i+1, truncate(rec.Content, 40), err)
		}
		if res.Deduplicated {
			summary.Deduplicated++
		} else {
			summary.Stored++
			if res.SupersededID != nil {
				summary.Superseded++
			}
		}
	}

	if *jsonOut {
		return writeIndentedJSON(a.Stdout, summary)
	}
	_, _ = fmt.Fprintf(a.Stdout, "Imported %d fact(s): %d stored, %d deduplicated, %d superseded\n",
		summary.Total, summary.Stored, summary.Deduplicated, summary.Superseded)
	return nil
}

func storeImportedFact(ctx context.Context, client *api.Client, input domain.StoreFactInput) (*domain.StoreFactResult, error) {
	return client.StoreFact(ctx, input)
}

func recordToStoreInput(rec portableFact, defaults domain.CallerContext, dedup domain.DedupMode) domain.StoreFactInput {
	scopeType := domain.ScopeType(strings.TrimSpace(rec.ScopeType))
	override := domain.CallerContext{
		CompanySlug:  strings.TrimSpace(rec.Company),
		TeamSlug:     strings.TrimSpace(rec.Team),
		UnitSlug:     strings.TrimSpace(rec.Unit),
		FunctionSlug: strings.TrimSpace(rec.Function),
		User:         strings.TrimSpace(rec.CreatedBy),
		Agent:        strings.TrimSpace(rec.SourceAgent),
		SessionID:    strings.TrimSpace(rec.SourceSessionID),
	}
	if slug := strings.TrimSpace(rec.ScopeSlug); slug != "" {
		switch scopeType {
		case domain.ScopeTeam, "":
			if override.TeamSlug == "" {
				override.TeamSlug = slug
			}
		case domain.ScopeUnit:
			if override.UnitSlug == "" {
				override.UnitSlug = slug
			}
		case domain.ScopeFunction:
			if override.FunctionSlug == "" {
				override.FunctionSlug = slug
			}
		case domain.ScopeCompany:
			if override.CompanySlug == "" {
				override.CompanySlug = slug
			}
		}
	}
	caller := defaults.Merge(override)
	// When targeting a unit scope explicitly (without a team in the record),
	// clear any inherited default team so it doesn't conflict with the target unit.
	if scopeType == domain.ScopeUnit && override.TeamSlug == "" && override.UnitSlug != "" {
		caller.TeamSlug = ""
	}
	return domain.StoreFactInput{
		Context:    caller,
		ScopeType:  scopeType,
		Content:    rec.Content,
		Summary:    rec.Summary,
		Tags:       rec.Tags,
		Metadata:   rec.Metadata,
		Confidence: rec.Confidence,
		TTLHours:   rec.TTLHours,
		DedupMode:  dedup,
	}
}

// parsePortableFacts parses JSONL (one JSON object per line), a JSON array,
// or a YAML list / `{facts: [...]}` document.
func parsePortableFacts(raw []byte) ([]portableFact, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, errors.New("facts input is empty")
	}

	// JSON array
	if trimmed[0] == '[' {
		var list []portableFact
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return nil, fmt.Errorf("parse JSON array: %w", err)
		}
		return validatePortableFacts(list)
	}

	// JSONL: first non-comment line starts with '{' and every line is a JSON object.
	if looksLikeJSONL(trimmed) {
		var list []portableFact
		scanner := bufio.NewScanner(bytes.NewReader(trimmed))
		scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		lineNo := 0
		for scanner.Scan() {
			lineNo++
			line := strings.TrimSpace(scanner.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			var rec portableFact
			if err := json.Unmarshal([]byte(line), &rec); err != nil {
				return nil, fmt.Errorf("parse JSONL line %d: %w", lineNo, err)
			}
			list = append(list, rec)
		}
		if err := scanner.Err(); err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		return validatePortableFacts(list)
	}

	// YAML list or {facts: [...]}
	var wrapper struct {
		Facts []portableFact `yaml:"facts"`
	}
	if err := yaml.Unmarshal(trimmed, &wrapper); err == nil && len(wrapper.Facts) > 0 {
		return validatePortableFacts(wrapper.Facts)
	}
	var list []portableFact
	if err := yaml.Unmarshal(trimmed, &list); err != nil {
		return nil, fmt.Errorf("parse YAML facts: %w", err)
	}
	return validatePortableFacts(list)
}

func looksLikeJSONL(trimmed []byte) bool {
	if trimmed[0] != '{' {
		return false
	}
	// If it's a single multi-line JSON object with a "facts" wrapper, treat it as YAML/JSON wrapper.
	var probe struct {
		Facts json.RawMessage `json:"facts"`
	}
	if err := json.Unmarshal(trimmed, &probe); err == nil && len(probe.Facts) > 0 {
		return false
	}
	return true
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

func truncate(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}
