package mcpserver

import (
	"context"
	"encoding/json"
	"strings"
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

func TestMCPServerInstructionsAndToolAnnotations(t *testing.T) {
	ctx := context.Background()
	svc := service.New(memory.New(), embedder.NewLocalHash(256))

	srv := NewServer(svc, domain.CallerContext{CompanySlug: "acme"})
	srvTransport, cliTransport := mcp.NewInMemoryTransports()

	go func() {
		_ = srv.Run(ctx, srvTransport)
	}()

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, cliTransport, nil)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	defer func() { _ = session.Close() }()

	initRes := session.InitializeResult()
	if initRes == nil {
		t.Fatal("InitializeResult() is nil")
	}
	if initRes.Instructions != ServerInstructions {
		t.Fatalf("InitializeResult().Instructions = %q, want %q", initRes.Instructions, ServerInstructions)
	}

	listed, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}

	type wantHint struct {
		readOnly    bool
		idempotent  bool
		destructive *bool
	}
	expected := map[string]wantHint{
		"search_facts":      {readOnly: true, idempotent: true},
		"list_facts":        {readOnly: true, idempotent: true},
		"get_org_hierarchy": {readOnly: true, idempotent: true},
		"store_fact":        {readOnly: false, idempotent: false, destructive: boolPtr(true)},
		"archive_fact":      {readOnly: false, idempotent: true, destructive: boolPtr(true)},
	}

	if len(listed.Tools) != len(expected) {
		t.Fatalf("listed %d tools, want %d", len(listed.Tools), len(expected))
	}

	for _, tool := range listed.Tools {
		want, ok := expected[tool.Name]
		if !ok {
			t.Fatalf("unexpected tool %q", tool.Name)
		}
		if tool.Title == "" {
			t.Errorf("tool %q missing Title", tool.Name)
		}
		if tool.Annotations == nil {
			t.Fatalf("tool %q missing Annotations", tool.Name)
		}
		if tool.Annotations.ReadOnlyHint != want.readOnly {
			t.Errorf("tool %q ReadOnlyHint = %v, want %v", tool.Name, tool.Annotations.ReadOnlyHint, want.readOnly)
		}
		if tool.Annotations.IdempotentHint != want.idempotent {
			t.Errorf("tool %q IdempotentHint = %v, want %v", tool.Name, tool.Annotations.IdempotentHint, want.idempotent)
		}
		if tool.Annotations.OpenWorldHint == nil || *tool.Annotations.OpenWorldHint {
			t.Errorf("tool %q OpenWorldHint = %v, want false", tool.Name, tool.Annotations.OpenWorldHint)
		}
		if want.destructive != nil {
			if tool.Annotations.DestructiveHint == nil || *tool.Annotations.DestructiveHint != *want.destructive {
				t.Errorf("tool %q DestructiveHint = %v, want %v", tool.Name, tool.Annotations.DestructiveHint, *want.destructive)
			}
		}
	}
}

// Clients may show the model only the text content, so what an agent needs to
// judge a fact has to be there and not just in the structured output.
func TestToolTextShowsProvenanceAndNearDuplicates(t *testing.T) {
	ctx := context.Background()
	svc := service.New(memory.New(), embedder.NewLocalHash(256))
	if _, err := svc.UpsertCompany(ctx, "acme", "Acme Corp"); err != nil {
		t.Fatalf("UpsertCompany: %v", err)
	}

	srv := NewServer(svc, domain.CallerContext{CompanySlug: "acme", User: "alice", Agent: "claude-code"})
	srvTransport, cliTransport := mcp.NewInMemoryTransports()
	go func() { _ = srv.Run(ctx, srvTransport) }()
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, cliTransport, nil)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	defer func() { _ = session.Close() }()

	call := func(tool string, args map[string]any) (string, *mcp.CallToolResult) {
		t.Helper()
		res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil || res.IsError {
			t.Fatalf("%s: err=%v res=%+v", tool, err, res)
		}
		return res.Content[0].(*mcp.TextContent).Text, res
	}
	const content = "Checkout uses pgxpool max 20 connections"
	store := func(extra map[string]any) (string, string) {
		t.Helper()
		args := map[string]any{"content": content, "scope_type": "company", "confidence": 0.6}
		for k, v := range extra {
			args[k] = v
		}
		text, res := call("store_fact", args)
		var out storeFactOut
		raw, _ := json.Marshal(res.StructuredContent)
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal store result: %v", err)
		}
		return text, out.Fact.ID
	}

	text, firstID := store(nil)
	if strings.Contains(text, "near-duplicate") {
		t.Errorf("first store reports near-duplicates: %q", text)
	}
	const provenance = "by alice via claude-code, confidence 0.6]"
	for tool, args := range map[string]map[string]any{
		"search_facts": {"query": content},
		"list_facts":   {"scope_type": "company"},
	} {
		if text, _ := call(tool, args); !strings.Contains(text, "[stored ") || !strings.Contains(text, provenance) {
			t.Errorf("%s text lacks provenance: %q", tool, text)
		}
	}

	text, secondID := store(nil)
	if !strings.Contains(text, "1 near-duplicate(s)") || !strings.Contains(text, "(id="+firstID+")") {
		t.Errorf("second store does not name the first as a near-duplicate: %q", text)
	}

	text, _ = store(map[string]any{"supersedes_fact_id": firstID})
	if !strings.Contains(text, "1 near-duplicate(s)") || !strings.Contains(text, "(id="+secondID+")") || strings.Contains(text, "(id="+firstID+")") {
		t.Errorf("superseding store should name only the fact still active: %q", text)
	}
}
