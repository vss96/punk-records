package memory

import (
	"context"
	"testing"
	"time"

	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/store"
)

func TestMemoryStoreOrgAndCascade(t *testing.T) {
	ctx := context.Background()
	st := New()

	co, err := st.UpsertCompany(ctx, "acme", "Acme Corp")
	if err != nil {
		t.Fatalf("UpsertCompany: %v", err)
	}
	unit, err := st.UpsertUnit(ctx, co.ID, "payments", "Payments Unit")
	if err != nil {
		t.Fatalf("UpsertUnit: %v", err)
	}
	teamA, err := st.UpsertTeam(ctx, co.ID, unit.ID, "checkout", "Checkout Team")
	if err != nil {
		t.Fatalf("UpsertTeam A: %v", err)
	}
	teamB, err := st.UpsertTeam(ctx, co.ID, unit.ID, "ledger", "Ledger Team")
	if err != nil {
		t.Fatalf("UpsertTeam B: %v", err)
	}
	fn, err := st.UpsertFunction(ctx, co.ID, "engineering", "Engineering")
	if err != nil {
		t.Fatalf("UpsertFunction: %v", err)
	}

	vec := []float32{1, 0, 0}
	_, err = st.InsertFact(ctx, &domain.Fact{
		CompanyID:      co.ID,
		ScopeType:      domain.ScopeTeam,
		TeamID:         &teamA.ID,
		Content:        "checkout timeout is 3s",
		Embedding:      vec,
		EmbeddingModel: "test",
		EmbeddingDim:   3,
		Tags:           []string{"db", "timeout"},
	}, nil)
	if err != nil {
		t.Fatalf("InsertFact teamA: %v", err)
	}
	_, err = st.InsertFact(ctx, &domain.Fact{
		CompanyID:      co.ID,
		ScopeType:      domain.ScopeTeam,
		TeamID:         &teamB.ID,
		Content:        "ledger secret",
		Embedding:      vec,
		EmbeddingModel: "test",
		EmbeddingDim:   3,
	}, nil)
	if err != nil {
		t.Fatalf("InsertFact teamB: %v", err)
	}
	_, err = st.InsertFact(ctx, &domain.Fact{
		CompanyID:      co.ID,
		ScopeType:      domain.ScopeUnit,
		UnitID:         &unit.ID,
		Content:        "payments unit SLO 99.95%",
		Embedding:      vec,
		EmbeddingModel: "test",
		EmbeddingDim:   3,
	}, nil)
	if err != nil {
		t.Fatalf("InsertFact unit: %v", err)
	}
	_, err = st.InsertFact(ctx, &domain.Fact{
		CompanyID:      co.ID,
		ScopeType:      domain.ScopeFunction,
		FunctionID:     &fn.ID,
		Content:        "engineering uses Go 1.27",
		Embedding:      vec,
		EmbeddingModel: "test",
		EmbeddingDim:   3,
	}, nil)
	if err != nil {
		t.Fatalf("InsertFact function: %v", err)
	}
	expired := time.Now().UTC().Add(-time.Minute)
	_, err = st.InsertFact(ctx, &domain.Fact{
		CompanyID:      co.ID,
		ScopeType:      domain.ScopeCompany,
		Content:        "expired company fact",
		ExpiresAt:      &expired,
		Embedding:      vec,
		EmbeddingModel: "test",
		EmbeddingDim:   3,
	}, nil)
	if err != nil {
		t.Fatalf("InsertFact expired: %v", err)
	}

	results, err := st.SearchCascade(ctx, store.CascadeSearchQuery{
		CompanyID: co.ID,
		Targets: []store.ScopeTarget{
			{ScopeType: domain.ScopeTeam, TeamID: &teamA.ID},
			{ScopeType: domain.ScopeUnit, UnitID: &unit.ID},
			{ScopeType: domain.ScopeFunction, FunctionID: &fn.ID},
			{ScopeType: domain.ScopeCompany},
		},
		QueryEmbedding: vec,
		EmbeddingModel: "test",
		EmbeddingDim:   3,
		MinSimilarity:  0.5,
		Limit:          10,
		Weights:        domain.DefaultScopeWeights(),
	})
	if err != nil {
		t.Fatalf("SearchCascade: %v", err)
	}
	if len(results) != 3 {
		t.Fatalf("expected 3 results (excluding teamB and expired), got %d", len(results))
	}
	if results[0].Fact.ScopeType != domain.ScopeTeam || results[1].Fact.ScopeType != domain.ScopeUnit || results[2].Fact.ScopeType != domain.ScopeFunction {
		t.Fatalf("unexpected ranking order: %+v", results)
	}
}
