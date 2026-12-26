package storetest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/store"
)

// Facts embedded with another model are listed, and found once their embedding
// is replaced. Facts no search returns, and other companies' facts, are not listed.
func testReplaceEmbeddings(t *testing.T, st store.Store) {
	ctx := context.Background()
	o := newOrg(t, st)
	scope := domain.TeamScope(o.teams[0].ID)
	oldEmb := embedding(t, "old-model", 1, 0, 0, 0)
	newEmb := embedding(t, mainModel, 0, 1, 0, 0)

	first := insert(t, st, newFact(o, scope, "first", oldEmb), nil)
	second, err := st.ProposeFact(ctx, newFact(o, domain.CompanyScope(), "second", oldEmb), nil)
	if err != nil {
		t.Fatal(err)
	}
	insert(t, st, newFact(o, scope, "already current", newEmb), nil)
	archived := insert(t, st, newFact(o, scope, "archived", oldEmb), nil)
	if err := st.ArchiveFact(ctx, o.company.ID, archived.ID); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour)
	gone := newFact(o, scope, "expired", oldEmb)
	gone.ExpiresAt = &past
	insert(t, st, gone, nil)
	other := newOrg(t, st)
	insert(t, st, newFact(other, domain.CompanyScope(), "another company", oldEmb), nil)

	list := func(limit, wantTotal int, want ...uuid.UUID) {
		t.Helper()
		facts, total, err := st.ListOtherEmbeddings(ctx, o.company.ID, mainModel, Dim, limit)
		if err != nil || total != wantTotal || len(facts) != len(want) {
			t.Fatalf("ListOtherEmbeddings(limit %d) = %v, %d, %v; want %v of %d", limit, ids(facts), total, err, want, wantTotal)
		}
		for i, id := range want {
			if facts[i].ID != id {
				t.Fatalf("ListOtherEmbeddings(limit %d) = %v, want %v", limit, ids(facts), want)
			}
		}
	}
	list(1, 2, first.ID)
	list(10, 2, first.ID, second.ID)

	if err := st.SetEmbedding(ctx, other.company.ID, first.ID, newEmb); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("SetEmbedding through another company = %v, want ErrNotFound", err)
	}
	if err := st.SetEmbedding(ctx, o.company.ID, first.ID, domain.Embedding{}); !errors.Is(err, domain.ErrInvalidInput) {
		t.Errorf("SetEmbedding without one = %v, want ErrInvalidInput", err)
	}
	if err := st.SetEmbedding(ctx, o.company.ID, first.ID, newEmb); err != nil {
		t.Fatal(err)
	}
	list(10, 1, second.ID)

	got, err := st.GetFact(ctx, o.company.ID, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.EmbeddingModel != mainModel || got.EmbeddingDim != Dim || !got.UpdatedAt.Equal(first.UpdatedAt) || got.Content != first.Content {
		t.Errorf("after SetEmbedding: got %+v, want only the embedding of %+v changed", got, first)
	}
	found, err := st.Search(ctx, store.SimilarInScopeQuery(o.company.ID, scope, newEmb, 0.99, 10))
	if err != nil || len(found) != 2 {
		t.Errorf("search with the new model found %v, %v; want the current and the replaced one", scoredIDs(found), err)
	}
}
