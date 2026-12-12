package postgres

import (
	"context"
	"fmt"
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

	slug := fmt.Sprintf("pgtest-co-%d", time.Now().UnixNano())
	co, err := st.UpsertCompany(ctx, slug, "PG Test Co")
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

func TestPostgresHNSWCrowdingAndGenericPlan(t *testing.T) {
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping PostgreSQL HNSW crowding integration test")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	const dim = 64
	const model = "crowding-test-64"
	st, err := New(ctx, dbURL, dim)
	if err != nil {
		t.Fatalf("New postgres store: %v", err)
	}
	defer st.Close()

	slug := fmt.Sprintf("pgtest-crowding-%d", time.Now().UnixNano())
	co, err := st.UpsertCompany(ctx, slug, "Crowding Test Co")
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

	// Query vector along axis 0: cosine similarity 1.0 with companyVec, 0.80 with teamVec.
	qVec := make([]float32, dim)
	qVec[0] = 1.0

	companyVec := make([]float32, dim)
	companyVec[0] = 1.0

	teamVec := make([]float32, dim)
	teamVec[0] = 0.8
	teamVec[1] = 0.6 // 0.8^2 + 0.6^2 = 1.0 unit vector

	// Seed 120 company facts (3x default hnsw.ef_search = 40) that are strictly closer
	// in raw vector distance than the team's facts. Without hnsw.iterative_scan, HNSW
	// post-filtering would exhaust ef_search on company rows and return 0 team rows.
	for i := 0; i < 120; i++ {
		_, err := st.InsertFact(ctx, &domain.Fact{
			CompanyID:      co.ID,
			ScopeType:      domain.ScopeCompany,
			Content:        fmt.Sprintf("company crowding fact %d", i),
			Embedding:      companyVec,
			EmbeddingModel: model,
			EmbeddingDim:   dim,
		}, nil)
		if err != nil {
			t.Fatalf("InsertFact company %d: %v", i, err)
		}
	}

	for i := 0; i < 2; i++ {
		_, err := st.InsertFact(ctx, &domain.Fact{
			CompanyID:      co.ID,
			ScopeType:      domain.ScopeTeam,
			TeamID:         &team.ID,
			Content:        fmt.Sprintf("checkout team fact %d", i),
			Embedding:      teamVec,
			EmbeddingModel: model,
			EmbeddingDim:   dim,
		}, nil)
		if err != nil {
			t.Fatalf("InsertFact team %d: %v", i, err)
		}
	}

	// Run 10 iterations (exceeding Postgres/pgx's 5-execution threshold for generic cached plans)
	// to verify both iterative HNSW scanning and literal embedding_dim partial-index matching.
	for iter := 0; iter < 10; iter++ {
		teamRes, err := st.SearchCascade(ctx, store.CascadeSearchQuery{
			CompanyID: co.ID,
			Targets: []store.ScopeTarget{
				{ScopeType: domain.ScopeTeam, TeamID: &team.ID},
			},
			QueryEmbedding: qVec,
			EmbeddingModel: model,
			EmbeddingDim:   dim,
			MinSimilarity:  0.5,
			Limit:          5,
			Weights:        domain.DefaultScopeWeights(),
		})
		if err != nil {
			t.Fatalf("iter %d team SearchCascade: %v", iter, err)
		}
		if len(teamRes) != 2 {
			t.Fatalf("iter %d: expected 2 team facts despite 120 closer company facts, got %d", iter, len(teamRes))
		}
	}

	// Also verify multi-scope cascade retrieves the 2 team facts alongside the 120 company facts
	// and ranks team facts first when scope weights favor team (0.80 * 1.00 = 0.80 > 1.00 * 0.75 = 0.75).
	cascadeRes, err := st.SearchCascade(ctx, store.CascadeSearchQuery{
		CompanyID: co.ID,
		Targets: []store.ScopeTarget{
			{ScopeType: domain.ScopeTeam, TeamID: &team.ID},
			{ScopeType: domain.ScopeCompany},
		},
		QueryEmbedding: qVec,
		EmbeddingModel: model,
		EmbeddingDim:   dim,
		MinSimilarity:  0.5,
		Limit:          5,
		Weights: domain.ScopeWeights{
			Team:     1.00,
			Unit:     0.90,
			Function: 0.85,
			Company:  0.75,
		},
	})
	if err != nil {
		t.Fatalf("multi-scope SearchCascade: %v", err)
	}
	if len(cascadeRes) < 2 || cascadeRes[0].Fact.ScopeType != domain.ScopeTeam || cascadeRes[1].Fact.ScopeType != domain.ScopeTeam {
		t.Fatalf("expected top 2 results to be team facts, got %+v", cascadeRes)
	}
}
