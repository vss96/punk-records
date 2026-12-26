package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/embedder"
	"github.com/vss96/punk-records/internal/service"
	"github.com/vss96/punk-records/internal/store/memory"
)

func TestBatchStoreAndReembedOverHTTP(t *testing.T) {
	ctx := context.Background()
	st := memory.New()
	srv := httptest.NewServer(NewServer(service.New(st, embedder.NewLocalHash(64)), "", nil).Handler())
	defer srv.Close()
	client := NewClient(srv.URL, "", nil)
	if _, err := client.UpsertCompany(ctx, "acme", "Acme"); err != nil {
		t.Fatal(err)
	}
	fact := func(company, content string) domain.StoreFactInput {
		return domain.StoreFactInput{Context: domain.CallerContext{CompanySlug: company}, ScopeType: domain.ScopeCompany, Content: content}
	}

	res, err := client.StoreFacts(ctx, []domain.StoreFactInput{fact("acme", "one"), fact("acme", "two")})
	if err != nil || len(res) != 2 || res[0].Status != domain.StatusActive {
		t.Fatalf("StoreFacts = %+v, %v", res, err)
	}

	res, err = client.StoreFacts(ctx, []domain.StoreFactInput{fact("acme", "three"), fact("nowhere", "four"), fact("acme", "five")})
	var failed *domain.BatchError
	if !errors.As(err, &failed) || failed.Index != 1 || !errors.Is(err, domain.ErrNotFound) || len(res) != 1 {
		t.Fatalf("StoreFacts with an unknown company = %+v, %v; want fact #2 not found and one result", res, err)
	}

	if _, err := client.StoreFacts(ctx, nil); !errors.Is(err, domain.ErrInvalidInput) {
		t.Errorf("empty batch: got %v, want ErrInvalidInput", err)
	}

	again := httptest.NewServer(NewServer(service.New(st, embedder.NewLocalHash(32)), "", nil).Handler())
	defer again.Close()
	got, err := NewClient(again.URL, "", nil).ReembedFacts(ctx, domain.ReembedInput{Context: domain.CallerContext{CompanySlug: "acme"}})
	if err != nil || got.Reembedded != 3 || got.Remaining != 0 {
		t.Errorf("ReembedFacts = %+v, %v; want 3 done", got, err)
	}
}

func TestBatchesWaitLongerThanOtherRequests(t *testing.T) {
	c := NewClient("http://punk.test", "", &http.Client{Timeout: time.Second})
	if got := c.forBatches().httpClient.Timeout; got != batchTimeout {
		t.Errorf("batch timeout = %v, want %v", got, batchTimeout)
	}
	if c.httpClient.Timeout != time.Second {
		t.Errorf("other requests now time out after %v", c.httpClient.Timeout)
	}
}
