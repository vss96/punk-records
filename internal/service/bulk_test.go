package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/embedder"
)

// pickyEmbedder fails for texts that contain "refused", and finishes earlier
// texts of a batch later, so a result that depended on timing would show.
type pickyEmbedder struct{ embedder.Embedder }

func (pickyEmbedder) Concurrency() int { return 4 }

func (e pickyEmbedder) Embed(ctx context.Context, text string, task embedder.TaskType) (domain.Embedding, error) {
	if strings.Contains(text, "refused") {
		return domain.Embedding{}, domain.ErrEmbeddingFailed
	}
	if strings.Contains(text, "slow") {
		time.Sleep(20 * time.Millisecond)
	}
	return e.Embedder.Embed(ctx, text, task)
}

func batch(contents ...string) []domain.StoreFactInput {
	var out []domain.StoreFactInput
	for _, c := range contents {
		out = append(out, domain.StoreFactInput{
			Context:   domain.CallerContext{CompanySlug: "acme", TeamSlug: "checkout"},
			Content:   c,
			DedupMode: domain.DedupSkip,
		})
	}
	return out
}

func TestStoreFactsKeepsOrderAndDeduplicatesWithinABatch(t *testing.T) {
	ctx := context.Background()
	svc := setupTestService(t)
	svc.embedder = pickyEmbedder{svc.embedder}

	res, err := svc.StoreFacts(ctx, batch("slow: retries stop after a day", "Refunds need two approvals", "slow: retries stop after a day"))
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 3 || res[0].Deduplicated || res[1].Deduplicated || !res[2].Deduplicated || res[2].FactID != res[0].FactID {
		t.Fatalf("got %+v, want the third fact to be the first", res)
	}
	if f, err := svc.GetFact(ctx, domain.CallerContext{CompanySlug: "acme"}, res[1].FactID); err != nil || f.Content != "Refunds need two approvals" {
		t.Errorf("second result names %+v, %v", f, err)
	}
}

func TestStoreFactsStopsAtTheFirstFailure(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		contents []string
		want     error
	}{
		"embedding":  {[]string{"slow one", "slow two", "refused", "four", "refused too"}, domain.ErrEmbeddingFailed},
		"validation": {[]string{"slow one", "slow two", "", "four"}, domain.ErrInvalidInput},
		"both":       {[]string{"slow one", "slow two", "refused", ""}, domain.ErrEmbeddingFailed},
	} {
		svc := setupTestService(t)
		svc.embedder = pickyEmbedder{svc.embedder}
		res, err := svc.StoreFacts(ctx, batch(tc.contents...))
		var failed *domain.BatchError
		if !errors.As(err, &failed) || failed.Index != 2 || !errors.Is(err, tc.want) || len(res) != 2 {
			t.Errorf("%s: got %d results and %v, want 2 and fact #3 to fail with %v", name, len(res), err, tc.want)
		}
		listed, err := svc.ListFacts(ctx, domain.ListFactsInput{Context: domain.CallerContext{CompanySlug: "acme", TeamSlug: "checkout"}})
		if err != nil || len(listed) != 2 {
			t.Errorf("%s: %d facts stored, %v; want the 2 before the failure", name, len(listed), err)
		}
	}
}

// serialEmbedder records how many texts it is given at once.
type serialEmbedder struct {
	embedder.Embedder
	open, most atomic.Int32
}

func (e *serialEmbedder) Embed(ctx context.Context, text string, task embedder.TaskType) (domain.Embedding, error) {
	e.most.Store(max(e.most.Load(), e.open.Add(1)))
	defer e.open.Add(-1)
	time.Sleep(time.Millisecond)
	return e.Embedder.Embed(ctx, text, task)
}

func TestStoreFactsKeepsToTheProvidersConcurrency(t *testing.T) {
	svc := setupTestService(t)
	ollama, err := embedder.New(embedder.Config{Provider: "ollama"})
	if err != nil || ollama.Concurrency() != 1 {
		t.Fatalf("Ollama gets %d texts at once, %v; want 1, so none waits out its timeout", ollama.Concurrency(), err)
	}
	serial := &serialEmbedder{Embedder: svc.embedder}
	svc.embedder = serial
	if _, err := svc.StoreFacts(context.Background(), batch("one", "two", "three", "four")); err != nil || serial.most.Load() != 1 {
		t.Errorf("%d texts at once, %v; want 1", serial.most.Load(), err)
	}
}

func TestStoreFactsChecksEachFactsScope(t *testing.T) {
	svc := setupTestService(t)
	member := asKey(t, svc, "agents", domain.RoleMember, "acme", "checkout")
	facts := batch("ours", "company-wide", "theirs")
	facts[1].ScopeType = domain.ScopeCompany
	facts[2].Context.TeamSlug = "ledger"
	res, err := member.StoreFacts(context.Background(), facts)
	var failed *domain.BatchError
	if !errors.As(err, &failed) || failed.Index != 2 || !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("got %v, want fact #3 to be forbidden", err)
	}
	if len(res) != 2 || res[0].Status != domain.StatusActive || res[1].Status != domain.StatusProposed {
		t.Errorf("got %+v, want one active and one proposed", res)
	}
	if _, err := svc.StoreFacts(context.Background(), nil); !errors.Is(err, domain.ErrInvalidInput) {
		t.Errorf("empty batch: got %v, want ErrInvalidInput", err)
	}
	if _, err := svc.StoreFacts(context.Background(), make([]domain.StoreFactInput, domain.MaxBatchFacts+1)); !errors.Is(err, domain.ErrInvalidInput) {
		t.Errorf("oversized batch: got %v, want ErrInvalidInput", err)
	}
}

func TestReembedMakesFactsSearchableAgain(t *testing.T) {
	ctx := context.Background()
	svc := setupTestService(t)
	acme := domain.CallerContext{CompanySlug: "acme", TeamSlug: "checkout"}
	var contents []string
	for i := range 5 {
		contents = append(contents, fmt.Sprintf("Service number %d listens on port 80%d", i, i))
	}
	stored, err := svc.StoreFacts(ctx, batch(contents...))
	if err != nil {
		t.Fatal(err)
	}

	svc.embedder = embedder.NewLocalHash(128) // the operator changes the model
	search := func() int {
		t.Helper()
		found, err := svc.SearchFacts(ctx, domain.SearchFactsInput{Context: acme, Query: contents[0]})
		if err != nil {
			t.Fatal(err)
		}
		return len(found)
	}
	if n := search(); n != 0 {
		t.Fatalf("search found %d facts of the old model", n)
	}

	member := asKey(t, svc, "agents", domain.RoleMember, "acme", "checkout")
	if _, err := member.ReembedFacts(ctx, domain.ReembedInput{}); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("with a member key: got %v, want ErrForbidden", err)
	}
	for _, step := range []struct {
		in         domain.ReembedInput
		done, left int
	}{
		{domain.ReembedInput{Context: acme, DryRun: true}, 0, 5},
		{domain.ReembedInput{Context: acme, Limit: 3}, 3, 2},
		{domain.ReembedInput{Context: acme, Limit: 3}, 2, 0},
		{domain.ReembedInput{Context: acme}, 0, 0},
	} {
		res, err := svc.ReembedFacts(ctx, step.in)
		if err != nil || res.Reembedded != step.done || res.Remaining != step.left || res.Dimensions != 128 {
			t.Fatalf("ReembedFacts(%+v) = %+v, %v; want %d done, %d left", step.in, res, err, step.done, step.left)
		}
	}
	if n := search(); n == 0 {
		t.Error("search still finds nothing")
	}
	if _, err := svc.GetFact(ctx, acme, stored[0].FactID); err != nil {
		t.Errorf("the fact lost its ID: %v", err)
	}
}
