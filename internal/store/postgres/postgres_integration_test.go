package postgres

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/vss96/punk-records/internal/store/storetest"
)

// TestStoreContract runs the shared store contract, including the HNSW
// crowding and generic-plan checks from ADR-0007, against a real PostgreSQL
// with pgvector. It needs TEST_DATABASE_URL (see `make test-integration`).
func TestStoreContract(t *testing.T) {
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping PostgreSQL store contract")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	st, err := New(ctx, dbURL, storetest.Dim)
	if err != nil {
		t.Fatalf("New postgres store: %v", err)
	}
	t.Cleanup(st.Close)
	storetest.Run(t, st)
}
