package service

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/embedder"
)

// StoreFacts stores inputs in order, each as StoreFact would, but embeds as
// many at once as the provider suits. It stops at the first fact that fails, with a *domain.BatchError,
// and returns the results of the facts before it, which stay stored.
func (s *Service) StoreFacts(ctx context.Context, inputs []domain.StoreFactInput) ([]domain.StoredFact, error) {
	if len(inputs) == 0 || len(inputs) > domain.MaxBatchFacts {
		return nil, fmt.Errorf("facts must hold 1 to %d facts, got %d: %w", domain.MaxBatchFacts, len(inputs), domain.ErrInvalidInput)
	}
	var failed *domain.BatchError
	now := time.Now().UTC()
	prepared := make([]preparedFact, 0, len(inputs))
	texts := make([]string, 0, len(inputs))
	for i, in := range inputs {
		p, err := s.prepareFact(ctx, in, now)
		if err != nil {
			failed = &domain.BatchError{Index: i, Err: err}
			break
		}
		prepared = append(prepared, p)
		texts = append(texts, p.req.textToEmbed())
	}

	embs, err := s.embedAll(ctx, texts)
	if err != nil {
		failed = &domain.BatchError{Index: len(embs), Err: err}
	}

	// In order, one at a time, so a fact is compared with those before it.
	out := make([]domain.StoredFact, 0, len(embs))
	for i, emb := range embs {
		res, err := s.storePrepared(ctx, prepared[i], emb)
		if err != nil {
			return out, &domain.BatchError{Index: i, Err: err}
		}
		out = append(out, domain.StoredFact{
			FactID:       res.Fact.ID,
			Status:       res.Fact.Status,
			Deduplicated: res.Deduplicated,
			SupersededID: res.SupersededID,
		})
	}
	if failed != nil {
		return out, failed
	}
	return out, nil
}

// embedAll embeds texts as documents, as many at once as the provider suits, and
// waits out its rate limits. If one fails, it returns
// the embeddings of the texts before the first that did, and that one's error.
func (s *Service) embedAll(ctx context.Context, texts []string) ([]domain.Embedding, error) {
	ctx = embedder.RetryRateLimits(ctx)
	embs := make([]domain.Embedding, len(texts))
	errs := make([]error, len(texts))
	var (
		mu     sync.Mutex
		next   int
		failed bool
		wg     sync.WaitGroup
	)
	// Texts are taken in order and none after a failure, so every text before
	// the first failed one has been embedded.
	take := func() (int, bool) {
		mu.Lock()
		defer mu.Unlock()
		if failed || next == len(texts) {
			return 0, false
		}
		next++
		return next - 1, true
	}
	for range min(s.embedder.Concurrency(), len(texts)) {
		wg.Go(func() {
			for i, ok := take(); ok; i, ok = take() {
				if embs[i], errs[i] = s.embedder.Embed(ctx, texts[i], embedder.TaskDocument); errs[i] != nil {
					mu.Lock()
					failed = true
					mu.Unlock()
				}
			}
		})
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			return embs[:i], err
		}
	}
	return embs, nil
}

// ReembedFacts embeds up to input.Limit of the company's facts that searches
// miss because another model embedded them, and reports how many are left. Only
// the embedding changes. Superseded, archived, and expired facts are left alone,
// since no search returns them. Only an admin may do this.
//
// On an error, the facts embedded before it keep their new embedding.
func (s *Service) ReembedFacts(ctx context.Context, input domain.ReembedInput) (*domain.ReembedResult, error) {
	if err := s.principal.CheckAdmin(); err != nil {
		return nil, err
	}
	companyID, err := s.resolveCompany(ctx, input.Context)
	if err != nil {
		return nil, err
	}
	res := &domain.ReembedResult{Model: s.embedder.Model(), Dimensions: s.embedder.Dimensions()}
	limit := clamp(input.Limit, domain.DefaultBatchFacts, domain.MaxBatchFacts)
	facts, total, err := s.store.ListOtherEmbeddings(ctx, companyID, res.Model, res.Dimensions, limit)
	if err != nil {
		return nil, err
	}
	res.Remaining = total
	if input.DryRun {
		return res, nil
	}

	texts := make([]string, len(facts))
	for i, f := range facts {
		texts[i] = textToEmbed(f.Summary, f.Content)
	}
	embs, embedErr := s.embedAll(ctx, texts)
	for i, emb := range embs {
		if err := s.store.SetEmbedding(ctx, companyID, facts[i].ID, emb); err != nil {
			return nil, fmt.Errorf("fact %s: %w", facts[i].ID, err)
		}
	}
	if embedErr != nil {
		return nil, fmt.Errorf("fact %s: %w", facts[len(embs)].ID, embedErr)
	}
	res.Reembedded = len(embs)
	res.Remaining = total - len(embs)
	return res, nil
}
