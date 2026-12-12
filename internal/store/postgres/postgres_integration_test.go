package postgres

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/embedder"
	"github.com/vss96/punk-records/internal/store"
)

func TestPostgresIntegration(t *testing.T) {
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping PostgreSQL integration test")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	emb := embedder.NewLocalHash(64)
	st, err := New(ctx, dbURL, emb.Dimensions())
	if err != nil {
		t.Fatalf("New postgres store: %v", err)
	}
	defer st.Close()

	co, err := st.UpsertCompany(ctx, "pgtest-co", "PG Test Co")
	if err != nil {
		t.Fatalf("UpsertCompany: %v", err)
	}
	unit, err := st.UpsertUnit(ctx, co.ID, "payments", "Payments")
	if err != nil {
		t.Fatalf("UpsertUnit: %v", err)
	}
	team, err := st.UpsertTeam(ctx, co.ID, unit.ID, "checkout", "Checkout")
	if err != nil {
		t.Fatalf("UpsertTeam: %v", err)
	}
	fn, err := st.UpsertFunction(ctx, co.ID, "engineering", "Engineering")
	if err != nil {
		t.Fatalf("UpsertFunction: %v", err)
	}

	vec, err := emb.Embed(ctx, "checkout postgres connection pool max 25", embedder.TaskDocument)
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	f1, err := st.InsertFact(ctx, &domain.Fact{
		CompanyID:      co.ID,
		ScopeType:      domain.ScopeTeam,
		TeamID:         &team.ID,
		Content:        "checkout postgres connection pool max 25",
		Tags:           []string{"postgres"},
		Embedding:      vec,
		EmbeddingModel: emb.Model(),
		EmbeddingDim:   emb.Dimensions(),
	}, nil)
	if err != nil {
		t.Fatalf("InsertFact: %v", err)
	}

	qVec, err := emb.Embed(ctx, "postgres connection pool", embedder.TaskQuery)
	if err != nil {
		t.Fatalf("Embed query: %v", err)
	}
	res, err := st.SearchCascade(ctx, store.CascadeSearchQuery{
		CompanyID: co.ID,
		Targets: []store.ScopeTarget{
			{ScopeType: domain.ScopeTeam, TeamID: &team.ID},
			{ScopeType: domain.ScopeUnit, UnitID: &unit.ID},
			{ScopeType: domain.ScopeFunction, FunctionID: &fn.ID},
			{ScopeType: domain.ScopeCompany},
		},
		QueryEmbedding: qVec,
		EmbeddingModel: emb.Model(),
		EmbeddingDim:   emb.Dimensions(),
		MinSimilarity:  0.1,
		Limit:          5,
		Weights:        domain.DefaultScopeWeights(),
	})
	if err != nil {
		t.Fatalf("SearchCascade: %v", err)
	}
	if len(res) == 0 || res[0].Fact.ID != f1.ID {
		t.Fatalf("expected stored fact %s in search results, got %+v", f1.ID, res)
	}

	if err := st.ArchiveFact(ctx, f1.ID); err != nil {
		t.Fatalf("ArchiveFact: %v", err)
	}
}
