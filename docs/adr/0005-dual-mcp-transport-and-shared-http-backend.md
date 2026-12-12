# ADR-0005: Dual MCP Transport and Shared Backend Interface

- **Status**: Accepted
- **Date**: 2026-12-12

## Context

Different AI coding agents and team setups connect to MCP servers differently:
- Local CLI/IDE agents (Claude Code, Cursor, Antigravity) commonly spawn a local subprocess over **stdio**.
- Shared/remote deployments and HTTP-capable clients connect directly to a central **Streamable HTTP** `/mcp` endpoint.
- Direct REST callers (`curl`, CI scripts, admin tooling) need standard HTTP endpoints to seed org entities and inspect/search facts.

Additionally, two implementation hazards exist with `github.com/modelcontextprotocol/go-sdk`:
1. `jsonschema-go` infers `uuid.UUID` (`[16]byte`) as JSON Schema `"type": "array"` even though `encoding/json` marshals `uuid.UUID` via `encoding.TextMarshaler` as a `"string"`, causing output schema validation to fail at runtime.
2. Any non-protocol log output written to `os.Stdout` corrupts stdio JSON-RPC framing.

## Decision

1. **Shared `mcpserver.Backend` interface**: `internal/mcpserver` defines a narrow `Backend` interface (`StoreFact`, `SearchFacts`, `ListFacts`, `ArchiveFact`, `GetOrgHierarchy`) implemented directly by both `*service.Service` (in-process inside `punkd` for `/mcp`) and `*api.Client` (HTTP client inside `punk-mcp` for stdio).
2. **Dual binaries**:
   - `cmd/punkd`: hosts the HTTP REST API, `/mcp` Streamable HTTP MCP handler (merging `X-Punk-*` headers onto `PUNK_*` defaults), embedding generation, and database pool.
   - `cmd/punk-mcp`: lightweight stdio MCP adapter forwarding calls to `punkd` over HTTP, with `slog` configured strictly to `os.Stderr`.
3. **String-ID MCP output DTOs**: `internal/mcpserver/server.go` maps `domain.Fact`, `domain.ScoredFact`, `domain.StoreFactResult`, and `domain.OrgHierarchy` into dedicated DTOs (`factDTO`, `scoredFactDTO`, `storeFactOut`, `orgHierarchyDTO`) with `string` IDs so inferred output JSON schemas match serialized JSON cleanly.

## Rationale & Trade-offs

- **Pros**:
  - One MCP tool definition set serves both local stdio agents and remote Streamable HTTP agents without drift.
  - Local `punk-mcp` processes require no database credentials or embedding API keys — only `PUNK_URL` (and optional `PUNK_API_KEY`).
  - `tools/list` exposes accurate JSON Schemas while `tools/call` populates both `TextContent` and validated `StructuredContent`.
- **Cons / Trade-offs**:
  - Requires keeping MCP DTO field mappings in sync when adding fields to `domain.Fact` or `domain.OrgHierarchy`.
  - Org entity creation (`UpsertCompany/Unit/Team/Function`) is intentionally exposed via REST (`/api/v1/companies...`) rather than MCP tools to prevent ad-hoc agent sessions from accidentally creating misspelled org entities.

## Alternatives Considered

- **Stdio MCP connecting directly to PostgreSQL**: Rejected because every developer workstation would need direct DB credentials, embedding API keys, and connection pool overhead.
- **Returning `Out = any` in `mcp.AddTool` to skip output schema validation**: Rejected because omitting `outputSchema` degrades typed MCP client tooling and hides schema drift.

## References

- [`internal/mcpserver/server.go`](../../internal/mcpserver/server.go)
- [`internal/api/client.go`](../../internal/api/client.go)
- [`internal/api/server.go`](../../internal/api/server.go)
- [`cmd/punkd/main.go`](../../cmd/punkd/main.go)
- [`cmd/punk-mcp/main.go`](../../cmd/punk-mcp/main.go)
