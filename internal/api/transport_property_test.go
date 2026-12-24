package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/embedder"
	"github.com/vss96/punk-records/internal/service"
	"github.com/vss96/punk-records/internal/store/memory"
	"pgregory.net/rapid"
)

// newSeededService returns a service over a fresh memory store holding the acme org.
func newSeededService(t *rapid.T) *service.Service {
	ctx := context.Background()
	svc := service.New(memory.New(), embedder.NewLocalHash(64))
	steps := []func() error{
		func() error { _, err := svc.UpsertCompany(ctx, "acme", "Acme"); return err },
		func() error { _, err := svc.UpsertUnit(ctx, "acme", "payments", "Payments"); return err },
		func() error { _, err := svc.UpsertTeam(ctx, "acme", "payments", "checkout", "Checkout"); return err },
		func() error { _, err := svc.UpsertTeam(ctx, "acme", "payments", "ledger", "Ledger"); return err },
		func() error { _, err := svc.UpsertFunction(ctx, "acme", "engineering", "Engineering"); return err },
		func() error { _, err := svc.UpsertCompany(ctx, "globex", "Globex"); return err },
	}
	for _, step := range steps {
		if err := step(); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	return svc
}

// sentinel names the domain error err wraps, or "other".
func sentinel(err error) string {
	for _, s := range []error{domain.ErrInvalidInput, domain.ErrUnauthorized, domain.ErrNotFound, domain.ErrConflict} {
		if errors.Is(err, s) {
			return s.Error()
		}
	}
	if err == nil {
		return "nil"
	}
	return "other"
}

// SetContextHeaders followed by ContextFromHeaders preserves every trimmed
// field of CallerContext that is a valid header value, and drops the rest.
func TestContextHeadersRoundTrip(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		part := rapid.OneOf(
			rapid.StringMatching(`[ \t]*[a-z0-9_-]{0,12}[ \t]*`),
			rapid.StringMatching(`[ \t]*[a-z]{1,4}[\n\r\x00\x7f\t][a-z]{1,4}[ \t]*`),
		)
		in := domain.CallerContext{
			CompanySlug:  part.Draw(t, "company"),
			TeamSlug:     part.Draw(t, "team"),
			UnitSlug:     part.Draw(t, "unit"),
			FunctionSlug: part.Draw(t, "function"),
			User:         part.Draw(t, "user"),
			SessionID:    part.Draw(t, "session"),
			Agent:        part.Draw(t, "agent"),
		}
		req, err := http.NewRequest(http.MethodGet, "http://punkd.local/api/v1/facts", nil)
		if err != nil {
			t.Fatal(err)
		}
		SetContextHeaders(req.Header, in)
		got := ContextFromHeaders(req)
		sendable := func(v string) string {
			v = strings.TrimSpace(v)
			if strings.ContainsAny(v, "\n\r\x00\x7f") {
				return ""
			}
			return v
		}
		want := domain.CallerContext{
			CompanySlug:  sendable(in.CompanySlug),
			TeamSlug:     sendable(in.TeamSlug),
			UnitSlug:     sendable(in.UnitSlug),
			FunctionSlug: sendable(in.FunctionSlug),
			User:         sendable(in.User),
			SessionID:    sendable(in.SessionID),
			Agent:        sendable(in.Agent),
		}
		if got != want {
			t.Fatalf("round-trip %+v -> %+v, want %+v", in, got, want)
		}
	})
}

// Every domain error the server writes reaches the client as the same domain error.
func TestDomainErrorsSurviveTheWire(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		kind := rapid.SampledFrom([]error{domain.ErrInvalidInput, domain.ErrUnauthorized, domain.ErrNotFound, domain.ErrConflict, errors.New("disk on fire")}).Draw(t, "kind")
		msg := rapid.StringMatching(`[a-z ]{0,20}`).Draw(t, "message")
		sent := fmt.Errorf("%s: %w", msg, kind)

		h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { writeError(w, sent) })
		got := NewClient("http://punkd.local", "", newHandlerHTTPClient(h)).ArchiveFact(context.Background(), domain.CallerContext{CompanySlug: "acme"}, [16]byte{})
		if sentinel(got) != sentinel(sent) {
			t.Fatalf("server sent %q (%s), client got %q (%s)", sent, sentinel(sent), got, sentinel(got))
		}
	})
}

// Calling the service through HTTP (api.Client -> api.Server) gives the same
// outcome as calling it directly, for random valid and invalid requests. Two
// identical service stacks run the same operations; results are compared
// ignoring IDs and timestamps, which differ between the stacks.
func TestHTTPIsATransparentAdapter(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		ctx := context.Background()
		direct := newSeededService(t)
		viaHTTP := NewClient("http://punkd.local", "", newHandlerHTTPClient(NewServer(newSeededService(t), "", nil).Handler()))

		caller := rapid.Custom(func(t *rapid.T) domain.CallerContext {
			return domain.CallerContext{
				CompanySlug:  rapid.SampledFrom([]string{"acme", "acme", "acme", "globex", "unknown", "acme\x00", ""}).Draw(t, "company"),
				TeamSlug:     rapid.SampledFrom([]string{"checkout", "ledger", "", "nope", "checkout\x00"}).Draw(t, "team"),
				FunctionSlug: rapid.SampledFrom([]string{"engineering", ""}).Draw(t, "function"),
				User:         rapid.SampledFrom([]string{"alice", "alice\nbob", ""}).Draw(t, "user"),
				SessionID:    rapid.SampledFrom([]string{"", "sess-1", "sess\r\n2"}).Draw(t, "session"),
				Agent:        rapid.SampledFrom([]string{"", "claude", "agent\x7fv1"}).Draw(t, "agent"),
			}
		})
		scopeType := rapid.SampledFrom([]domain.ScopeType{"", "team", "unit", "function", "company", " company ", "squad"})
		text := rapid.SampledFrom([]string{"postgres pool size", "deploy canary", "postgres pool size is 20", "  ", "cache ttl retry"})
		tags := rapid.SliceOfN(rapid.SampledFrom([]string{"db", "ops", " db ", ""}), 0, 3)
		// JSON cannot carry NaN or infinities, so only finite numbers are drawn here.
		floor := rapid.Ptr(rapid.Float64Range(-0.5, 1.5), true)

		commit := strings.Repeat("a1", 20)
		sources := rapid.SampledFrom([]domain.Source{
			{Repo: "github.com/acme/app", Path: "db.go", Commit: commit},
			{Repo: "https://github.com/acme/app.git", Path: "./db.go", Commit: commit},
			{URL: "https://wiki.test/runbook"},
			{Repo: "github.com/acme/app", Path: "../db.go", Commit: commit},
		})

		type factPair struct{ direct, http uuid.UUID }
		missing := uuid.New()
		ids := []factPair{{missing, missing}}

		for i := range rapid.IntRange(1, 15).Draw(t, "steps") {
			label := fmt.Sprintf("step %d", i)
			var a, b string
			switch rapid.SampledFrom([]string{"org", "store", "store", "search", "list", "get", "archive", "verify"}).Draw(t, label) {
			case "org":
				a, b = runOrgStep(ctx, t, direct, viaHTTP)
			case "store":
				in := domain.StoreFactInput{
					Context:    caller.Draw(t, "caller"),
					ScopeType:  scopeType.Draw(t, "scope"),
					Content:    text.Draw(t, "content"),
					Tags:       tags.Draw(t, "tags"),
					Sources:    rapid.SliceOfN(sources, 0, 2).Draw(t, "sources"),
					Confidence: rapid.SampledFrom([]float32{0, 0.5, 1, 1.5, -1}).Draw(t, "confidence"),
					DedupMode:  rapid.SampledFrom([]domain.DedupMode{"", "skip", "supersede", "merge"}).Draw(t, "dedup"),
					TTLHours:   rapid.Ptr(rapid.SampledFrom([]int{-1, 0, 1, 48}), true).Draw(t, "ttl"),
				}
				r1, err1 := direct.StoreFact(ctx, in)
				r2, err2 := viaHTTP.StoreFact(ctx, in)
				if err1 == nil && err2 == nil {
					ids = append(ids, factPair{r1.Fact.ID, r2.Fact.ID})
					if !r1.Deduplicated || !r2.Deduplicated {
						// Advance past CreatedAt so later inserts never tie on coarse clocks and fall back to UUID ordering.
						for !time.Now().UTC().After(r1.Fact.CreatedAt) || !time.Now().UTC().After(r2.Fact.CreatedAt) {
							time.Sleep(10 * time.Microsecond)
						}
					}
				}
				a, b = describeStore(r1, err1), describeStore(r2, err2)
			case "search":
				in := domain.SearchFactsInput{
					Context:       caller.Draw(t, "caller"),
					Query:         text.Draw(t, "query"),
					TeamOnly:      rapid.Bool().Draw(t, "team only"),
					Tags:          tags.Draw(t, "tags"),
					Limit:         rapid.IntRange(-1, 5).Draw(t, "limit"),
					MinSimilarity: floor.Draw(t, "floor"),

					UnverifiedWeight: floor.Draw(t, "unverified weight"),
				}
				if s := scopeType.Draw(t, "scope filter"); s != "" {
					in.Scopes = []domain.ScopeType{s}
				}
				r1, err1 := direct.SearchFacts(ctx, in)
				r2, err2 := viaHTTP.SearchFacts(ctx, in)
				a, b = describeSearch(r1, err1), describeSearch(r2, err2)
			case "list":
				in := domain.ListFactsInput{
					Context:   caller.Draw(t, "caller"),
					ScopeType: scopeType.Draw(t, "scope"),
					Tag:       rapid.SampledFrom([]string{"", "db", "ops"}).Draw(t, "tag"),
					Limit:     rapid.IntRange(-1, 5).Draw(t, "limit"),
					Offset:    rapid.IntRange(-1, 2).Draw(t, "offset"),
				}
				r1, err1 := direct.ListFacts(ctx, in)
				r2, err2 := viaHTTP.ListFacts(ctx, in)
				a, b = describeList(r1, err1), describeList(r2, err2)
			case "get":
				c := caller.Draw(t, "caller")
				pair := rapid.SampledFrom(ids).Draw(t, "fact")
				f1, err1 := direct.GetFact(ctx, c, pair.direct)
				f2, err2 := viaHTTP.GetFact(ctx, c, pair.http)
				a, b = describeGet(f1, err1), describeGet(f2, err2)
			case "verify":
				in := domain.VerifyFactInput{Context: caller.Draw(t, "caller")}
				if rapid.Bool().Draw(t, "with a commit?") {
					in.Commits = map[string]string{
						rapid.SampledFrom([]string{"github.com/acme/app", "git@github.com:acme/app.git", "github.com/acme/lib", "app"}).Draw(t, "repo"): rapid.SampledFrom([]string{commit, "abc123"}).Draw(t, "commit"),
					}
				}
				pair := rapid.SampledFrom(ids).Draw(t, "fact")
				f1, err1 := direct.VerifyFact(ctx, pair.direct, in)
				f2, err2 := viaHTTP.VerifyFact(ctx, pair.http, in)
				a, b = describeGet(f1, err1), describeGet(f2, err2)
			case "archive":
				c := caller.Draw(t, "caller")
				pair := rapid.SampledFrom(ids).Draw(t, "fact")
				err1 := direct.ArchiveFact(ctx, c, pair.direct)
				err2 := viaHTTP.ArchiveFact(ctx, c, pair.http)
				a, b = sentinel(err1), sentinel(err2)
			}
			if a != b {
				t.Fatalf("%s differs:\n direct: %s\n   HTTP: %s", label, a, b)
			}
		}
	})
}

func runOrgStep(ctx context.Context, t *rapid.T, a, b fullAPI) (string, string) {
	co := rapid.SampledFrom([]string{"acme", " acme ", "globex", "initech", "unknown", "", "  "}).Draw(t, "company")
	unit := rapid.SampledFrom([]string{"payments", "growth", "", "  "}).Draw(t, "unit")
	team := rapid.SampledFrom([]string{"checkout", "ledger", "billing", "", "  "}).Draw(t, "team")
	fn := rapid.SampledFrom([]string{"engineering", "security", "", "  "}).Draw(t, "function")
	name := rapid.SampledFrom([]string{"Display Name", " Trimmed ", "", "  "}).Draw(t, "name")

	switch rapid.SampledFrom([]string{
		"upsert_company", "list_companies",
		"upsert_unit", "list_units",
		"upsert_team", "list_teams",
		"upsert_function", "list_functions",
		"hierarchy",
	}).Draw(t, "org op") {
	case "upsert_company":
		r1, e1 := a.UpsertCompany(ctx, co, name)
		r2, e2 := b.UpsertCompany(ctx, co, name)
		return describePtr(r1, e1, fmtCompany), describePtr(r2, e2, fmtCompany)
	case "list_companies":
		r1, e1 := a.ListCompanies(ctx)
		r2, e2 := b.ListCompanies(ctx)
		return describeSlice(r1, e1, fmtCompany), describeSlice(r2, e2, fmtCompany)
	case "upsert_unit":
		r1, e1 := a.UpsertUnit(ctx, co, unit, name)
		r2, e2 := b.UpsertUnit(ctx, co, unit, name)
		return describePtr(r1, e1, fmtUnit), describePtr(r2, e2, fmtUnit)
	case "list_units":
		r1, e1 := a.ListUnits(ctx, co)
		r2, e2 := b.ListUnits(ctx, co)
		return describeSlice(r1, e1, fmtUnit), describeSlice(r2, e2, fmtUnit)
	case "upsert_team":
		r1, e1 := a.UpsertTeam(ctx, co, unit, team, name)
		r2, e2 := b.UpsertTeam(ctx, co, unit, team, name)
		return describePtr(r1, e1, fmtTeam), describePtr(r2, e2, fmtTeam)
	case "list_teams":
		r1, e1 := a.ListTeams(ctx, co)
		r2, e2 := b.ListTeams(ctx, co)
		return describeSlice(r1, e1, fmtTeam), describeSlice(r2, e2, fmtTeam)
	case "upsert_function":
		r1, e1 := a.UpsertFunction(ctx, co, fn, name)
		r2, e2 := b.UpsertFunction(ctx, co, fn, name)
		return describePtr(r1, e1, fmtFunction), describePtr(r2, e2, fmtFunction)
	case "list_functions":
		r1, e1 := a.ListFunctions(ctx, co)
		r2, e2 := b.ListFunctions(ctx, co)
		return describeSlice(r1, e1, fmtFunction), describeSlice(r2, e2, fmtFunction)
	default:
		r1, e1 := a.GetOrgHierarchy(ctx, co)
		r2, e2 := b.GetOrgHierarchy(ctx, co)
		return describePtr(r1, e1, fmtHierarchy), describePtr(r2, e2, fmtHierarchy)
	}
}

func fmtCompany(c domain.Company) string   { return c.Slug + ":" + c.Name }
func fmtUnit(u domain.Unit) string         { return u.Slug + ":" + u.Name }
func fmtTeam(t domain.Team) string         { return t.UnitSlug + "/" + t.Slug + ":" + t.Name }
func fmtFunction(f domain.Function) string { return f.Slug + ":" + f.Name }
func fmtHierarchy(h domain.OrgHierarchy) string {
	return fmt.Sprintf("co=%s units=%s teams=%s funcs=%s",
		fmtCompany(h.Company),
		describeSlice(h.Units, nil, fmtUnit),
		describeSlice(h.Teams, nil, fmtTeam),
		describeSlice(h.Functions, nil, fmtFunction))
}

func describePtr[T any](v *T, err error, format func(T) string) string {
	if err != nil {
		return "error " + sentinel(err)
	}
	return format(*v)
}

func describeSlice[T any](items []T, err error, format func(T) string) string {
	if err != nil {
		return "error " + sentinel(err)
	}
	if items == nil {
		return "nil"
	}
	parts := make([]string, len(items))
	for i, it := range items {
		parts[i] = format(it)
	}
	return "[" + strings.Join(parts, "; ") + "]"
}

func describeFact(f domain.Fact) string {
	return fmt.Sprintf("%s:%s %q tags=%v conf=%v status=%s superseded=%v expires=%v by=%s sources=%v verified=%v/%s/%s/%v",
		f.Scope.Type(), f.ScopeSlug, f.Content, f.Tags, f.Confidence, f.Status, f.SupersededBy != nil, f.ExpiresAt != nil, f.CreatedBy,
		f.Sources, f.LastVerifiedAt != nil, f.LastVerifiedBy, f.LastVerifiedAgent, f.LastVerifiedCommits)
}

func describeGet(f *domain.Fact, err error) string {
	if err != nil {
		return "error " + sentinel(err)
	}
	return describeFact(*f)
}

func describeStore(r *domain.StoreFactResult, err error) string {
	if err != nil {
		return "error " + sentinel(err)
	}
	return fmt.Sprintf("%s dedup=%v superseded=%v similar=%d", describeFact(r.Fact), r.Deduplicated, r.SupersededID != nil, len(r.SimilarExisting))
}

func describeSearch(res []domain.ScoredFact, err error) string {
	return describeSlice(res, err, func(r domain.ScoredFact) string {
		return fmt.Sprintf("%s score=%.9f", describeFact(r.Fact), r.FinalScore)
	})
}

func describeList(facts []domain.Fact, err error) string {
	return describeSlice(facts, err, describeFact)
}
