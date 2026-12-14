package mcpserver

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/embedder"
	"github.com/vss96/punk-records/internal/service"
	"github.com/vss96/punk-records/internal/store/memory"
)

func TestMCPToolsEndToEnd(t *testing.T) {
	ctx := context.Background()
	svc := service.New(memory.New(), embedder.NewLocalHash(256))

	if _, err := svc.UpsertCompany(ctx, "acme", "Acme Corp"); err != nil {
		t.Fatalf("UpsertCompany: %v", err)
	}
	if _, err := svc.UpsertUnit(ctx, "acme", "payments", "Payments"); err != nil {
		t.Fatalf("UpsertUnit: %v", err)
	}
	if _, err := svc.UpsertTeam(ctx, "acme", "payments", "checkout", "Checkout"); err != nil {
		t.Fatalf("UpsertTeam: %v", err)
	}
	if _, err := svc.UpsertFunction(ctx, "acme", "engineering", "Engineering"); err != nil {
		t.Fatalf("UpsertFunction: %v", err)
	}

	defaults := domain.CallerContext{
		CompanySlug:  "acme",
		TeamSlug:     "checkout",
		FunctionSlug: "engineering",
		SessionID:    "mcp-sess-1",
	}

	srv := NewServer(svc, defaults)
	srvTransport, cliTransport := mcp.NewInMemoryTransports()

	srvErrCh := make(chan error, 1)
	go func() {
		srvErrCh <- srv.Run(ctx, srvTransport)
	}()

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, cliTransport, nil)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	defer func() { _ = session.Close() }()

	// 1. get_org_hierarchy
	orgRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "get_org_hierarchy",
		Arguments: map[string]any{},
	})
	if err != nil || orgRes.IsError {
		t.Fatalf("get_org_hierarchy failed: err=%v res=%+v", err, orgRes)
	}

	// 2. store_fact (defaults to team scope)
	storeRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "store_fact",
		Arguments: map[string]any{
			"content": "Checkout service uses pgxpool max 20 connections",
			"tags":    []string{"postgres"},
		},
	})
	if err != nil || storeRes.IsError {
		t.Fatalf("store_fact failed: err=%v res=%+v", err, storeRes)
	}

	var stored storeFactOut
	rawStruct, _ := json.Marshal(storeRes.StructuredContent)
	if err := json.Unmarshal(rawStruct, &stored); err != nil {
		t.Fatalf("unmarshal store structured result: %v", err)
	}

	// 3. search_facts
	searchRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "search_facts",
		Arguments: map[string]any{
			"query":          "pgxpool connection limit",
			"min_similarity": 0.05,
		},
	})
	if err != nil || searchRes.IsError {
		t.Fatalf("search_facts failed: err=%v res=%+v", err, searchRes)
	}
	var searchOut searchFactsOut
	rawSearch, _ := json.Marshal(searchRes.StructuredContent)
	if err := json.Unmarshal(rawSearch, &searchOut); err != nil {
		t.Fatalf("unmarshal search structured result: %v", err)
	}
	if searchOut.Count != 1 || searchOut.Results[0].Fact.ID != stored.Fact.ID {
		t.Fatalf("unexpected search results: %+v", searchOut)
	}

	// 4. list_facts
	listRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "list_facts",
		Arguments: map[string]any{},
	})
	if err != nil || listRes.IsError {
		t.Fatalf("list_facts failed: err=%v res=%+v", err, listRes)
	}

	// 5. archive_fact from another company fails and leaves the fact alone.
	if _, err := svc.UpsertCompany(ctx, "globex", "Globex"); err != nil {
		t.Fatalf("UpsertCompany globex: %v", err)
	}
	foreignRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "archive_fact",
		Arguments: map[string]any{"id": stored.Fact.ID, "company": "globex"},
	})
	if err != nil || !foreignRes.IsError {
		t.Fatalf("archive_fact from another company: want a tool error, got err=%v res=%+v", err, foreignRes)
	}

	// 6. archive_fact
	archRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "archive_fact",
		Arguments: map[string]any{
			"id": stored.Fact.ID,
		},
	})
	if err != nil || archRes.IsError {
		t.Fatalf("archive_fact failed: err=%v res=%+v", err, archRes)
	}
}
