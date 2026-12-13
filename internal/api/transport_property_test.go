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

// SetContextHeaders followed by ContextFromHeaders preserves every trimmed field of CallerContext.
func TestContextHeadersRoundTrip(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		part := rapid.StringMatching(`[ \t]*[a-z0-9_-]{0,12}[ \t]*`)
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
		want := domain.CallerContext{
			CompanySlug:  strings.TrimSpace(in.CompanySlug),
			TeamSlug:     strings.TrimSpace(in.TeamSlug),
			UnitSlug:     strings.TrimSpace(in.UnitSlug),
			FunctionSlug: strings.TrimSpace(in.FunctionSlug),
			User:         strings.TrimSpace(in.User),
			SessionID:    strings.TrimSpace(in.SessionID),
			Agent:        strings.TrimSpace(in.Agent),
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
				CompanySlug:  rapid.SampledFrom([]string{"acme", "acme", "acme", "globex", "unknown", ""}).Draw(t, "company"),
				TeamSlug:     rapid.SampledFrom([]string{"checkout", "ledger", "", "nope"}).Draw(t, "team"),
				FunctionSlug: rapid.SampledFrom([]string{"engineering", ""}).Draw(t, "function"),
				User:         "alice",
			}
		})
		scopeType := rapid.SampledFrom([]domain.ScopeType{"", "team", "unit", "function", "company", " company ", "squad"})
		text := rapid.SampledFrom([]string{"postgres pool size", "deploy canary", "postgres pool size is 20", "  ", "cache ttl retry"})
		tags := rapid.SliceOfN(rapid.SampledFrom([]string{"db", "ops", " db ", ""}), 0, 3)
		// JSON cannot carry NaN or infinities, so only finite numbers are drawn here.
		floor := rapid.Ptr(rapid.Float64Range(-0.5, 1.5), true)

		type factPair struct{ direct, http uuid.UUID }
		missing := uuid.New()
		ids := []factPair{{missing, missing}}

		for i := range rapid.IntRange(1, 15).Draw(t, "steps") {
			label := fmt.Sprintf("step %d", i)
			var a, b string
			switch rapid.SampledFrom([]string{"store", "store", "search", "list", "get", "archive"}).Draw(t, label) {
			case "store":
				in := domain.StoreFactInput{
					Context:    caller.Draw(t, "caller"),
					ScopeType:  scopeType.Draw(t, "scope"),
					Content:    text.Draw(t, "content"),
					Tags:       tags.Draw(t, "tags"),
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

func describeFact(f domain.Fact) string {
	return fmt.Sprintf("%s:%s %q tags=%v conf=%v status=%s superseded=%v expires=%v by=%s",
		f.Scope.Type(), f.ScopeSlug, f.Content, f.Tags, f.Confidence, f.Status, f.SupersededBy != nil, f.ExpiresAt != nil, f.CreatedBy)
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
	if err != nil {
		return "error " + sentinel(err)
	}
	parts := make([]string, len(res))
	for i, r := range res {
		parts[i] = fmt.Sprintf("%s score=%.9f", describeFact(r.Fact), r.FinalScore)
	}
	return "[" + strings.Join(parts, "; ") + "]"
}

func describeList(facts []domain.Fact, err error) string {
	if err != nil {
		return "error " + sentinel(err)
	}
	parts := make([]string, len(facts))
	for i, f := range facts {
		parts[i] = describeFact(f)
	}
	return "[" + strings.Join(parts, "; ") + "]"
}
