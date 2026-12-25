package storetest

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/store"
)

// Two proposals to replace one fact are each approved several times at once.
// One approval wins; the others are conflicts that change nothing.
func testConcurrentReviews(t *testing.T, st store.Store) {
	ctx := context.Background()
	o := newOrg(t, st)
	emb := embedding(t, mainModel, 1, 0, 0, 0)
	old := insert(t, st, newFact(o, domain.CompanyScope(), "contended", emb), nil)
	var proposals []uuid.UUID
	for _, content := range []string{"replacement a", "replacement b"} {
		f, err := st.ProposeFact(ctx, newFact(o, domain.CompanyScope(), content, emb), &old.ID)
		if err != nil {
			t.Fatalf("ProposeFact: %v", err)
		}
		proposals = append(proposals, f.ID)
	}

	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		won  []uuid.UUID
		errs []error
	)
	for i := range 8 {
		wg.Go(func() {
			f, err := st.ReviewFact(ctx, o.company.ID, proposals[i%2], store.Review{Approve: true})
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, err)
				return
			}
			won = append(won, f.ID)
		})
	}
	wg.Wait()

	if len(won) != 1 {
		t.Fatalf("%d approvals succeeded, want exactly 1; errors: %v", len(won), errs)
	}
	for _, err := range errs {
		if !errors.Is(err, domain.ErrConflict) {
			t.Errorf("losing approval: want ErrConflict, got %v", err)
		}
	}
	if got, err := st.GetFact(ctx, o.company.ID, old.ID); err != nil || got.Status != domain.StatusSuperseded || !sameID(got.SupersededBy, &won[0]) {
		t.Errorf("replaced fact = %+v, %v; want superseded by %s", got, err, won[0])
	}
	// The other one still waits, for someone to reject it.
	if waiting, err := st.ListProposals(ctx, o.company.ID, 0, 0); err != nil || len(waiting) != 1 || waiting[0].ID == won[0] {
		t.Errorf("still waiting = %v, %v; want the losing proposal", ids(waiting), err)
	}
}
