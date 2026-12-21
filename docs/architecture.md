# Architecture

Punk Records is structured as a shared knowledge daemon (`punkd`) backed by PostgreSQL + `pgvector`, paired with a thin stdio MCP adapter (`punk-mcp`) for local agent runtimes.

## Component Topology

```mermaid
flowchart LR
    LocalAgent["Local Agent (Claude / Cursor / CLI)"] -->|stdio JSON-RPC| PunkMCP["cmd/punk-mcp"]
    PunkMCP -->|HTTP REST + Bearer + JSON| APIServer
    RemoteAgent["Remote / HTTP Agent"] -->|Streamable HTTP /mcp + X-Punk-*| APIServer

    subgraph Punkd["cmd/punkd"]
        APIServer["internal/api.Server"]
        MCPServer["internal/mcpserver"]
        Service["internal/service.Service"]
        Embedder["internal/embedder.Embedder"]
        StoreIface["internal/store.Store"]

        APIServer -->|/api/v1/*| Service
        APIServer -->|/mcp| MCPServer
        MCPServer --> Service
        Service --> Embedder
        Service --> StoreIface
    end

    Embedder -->|HTTPS /api/embed| EmbBackends["OpenAI / Gemini / Ollama / localhash"]
    StoreIface -->|pgxpool + pgvector| PG["PostgreSQL + pgvector"]
    StoreIface -->|in-memory fallback| Mem["memory.Store"]
```

## Matrix Data Model & Schema Constraints

Organizations use a **tree + cross-cutting axis** model in [`migrations/001_init.sql`](../migrations/001_init.sql):

- **Structural tree**: `companies` → `units` → `teams`
- **Cross-cutting axis**: `companies` → `functions`
- **Facts**: `facts` stores an unconstrained `embedding vector` column alongside `embedding_model` and `embedding_dim`, plus nullable `team_id`, `unit_id`, and `function_id` columns.

Integrity is enforced in PostgreSQL via:
- **Composite foreign keys**: `teams(company_id, unit_id)` → `units(company_id, id)` and `facts(company_id, <entity>_id)` → `<entities>(company_id, id)` guarantee all relationships stay inside one company.
- **Scope exclusivity (`chk_fact_scope_columns`)**: ensures `scope_type` matches exactly which foreign key column (`team_id`, `unit_id`, `function_id`, or none for `company`) is populated.
- **Partial indexes**: B-tree indexes per active scope (`idx_facts_active_team`, `idx_facts_active_unit`, `idx_facts_active_function`, `idx_facts_active_company`), a GIN index on `tags` (`idx_facts_tags_gin`), an expiration index (`idx_facts_expires_at`), and a dynamic partial expression HNSW index (`idx_facts_embedding_hnsw_<dim>`) created on startup for dimensions `1 <= dim <= 2000`.

## Request & Query Execution Flows

```mermaid
sequenceDiagram
    participant A as Agent Session
    participant S as service.Service
    participant E as embedder.Embedder
    participant DB as store.Store

    Note over A,DB: Storing a fact (store_fact / POST /api/v1/facts)
    A->>S: StoreFact(context, scope_type, content, dedup_mode)
    S->>DB: ResolveContext (team -> auto-resolve unit)
    S->>E: Embed(summary + content, TaskDocument)
    E-->>S: validated domain.Embedding
    S->>DB: Search(SimilarInScopeQuery, sim >= 0.90)
    alt dedup_mode=skip and sim >= 0.92
        S-->>A: existing fact (deduplicated=true)
    else insert (with optional atomic supersede)
        S->>DB: InsertFact(fact, supersedeID)
        S-->>A: stored fact
    end

    Note over A,DB: Searching facts (search_facts / POST /api/v1/facts/search)
    A->>S: SearchFacts(context, query, team_only, scopes)
    S->>DB: ResolveContext
    S->>S: cascadeScopes
    S->>E: Embed(query, TaskQuery)
    E-->>S: validated query Embedding
    S->>DB: Search (per-scope top-K UNION ALL)
    DB-->>S: ranked by similarity * scope_weight
    S-->>A: ScoredFact list
```

### Why Per-Scope Top-K Retrieval Matters

In [`internal/store/postgres/postgres.go`](../internal/store/postgres/postgres.go), `Search` executes one `ORDER BY f.embedding::vector(D) <=> $1::vector(D) LIMIT $perScopeLimit` branch per active target scope (`team`, `unit`, `function`, `company`) joined via `UNION ALL`, then filters `similarity >= min_similarity` and ranks by `similarity * scope_weight`.

Running `LIMIT` inside each branch — combined with `SET hnsw.iterative_scan = 'relaxed_order'` on pooled connections (pgvector 0.8+; on older pgvector `punkd` logs a warning and runs without it) and an inlined literal `f.embedding_dim = <dim>` predicate (see [ADR-0007](adr/0007-pgvector-hnsw-iterative-scan-and-literal-dim-predicate.md)) — guarantees two properties:
1. A large `company` or `function` corpus cannot push relevant `team` facts out of the candidate pool (neither at the SQL `LIMIT` layer nor inside `pgvector`'s `hnsw.ef_search` post-filter) before weights are applied.
2. Each branch matches the partial HNSW expression index cleanly inside PostgreSQL across both custom and generic cached query plans.

Each branch only uses the HNSW index when its scope holds more than `PUNK_EXACT_SEARCH_MAX_FACTS` matching facts (1,000 by default); smaller scopes are ranked by exact distance, and an HNSW branch that comes back with fewer than `perScopeLimit` rows falls back to exact. Duplicate detection (`Search` with `store.SimilarInScopeQuery`, which sets `SearchQuery.Exact`) is always exact. HNSW can split into unreachable islands when many facts share an identical vector, so neither dedup nor small scopes depend on it ([ADR-0011](adr/0011-exact-dedup-and-guarded-hnsw-cascade-search.md)).

## Security, Configuration & Operations

- **Authentication**: When `PUNK_API_KEY` is non-empty, [`internal/api/server.go`](../internal/api/server.go) protects all `/api/v1/*` routes and `/mcp` with constant-time Bearer token comparison (`subtle.ConstantTimeCompare`), leaving `GET /healthz` unauthenticated for probes. When it is empty, `punkd` listens on loopback only unless `PUNK_ADDR` is set, and warns at startup if that address is not loopback.
- **Context Merging**: Explicit request body fields and MCP tool arguments override `X-Punk-*` headers. On `/mcp`, headers in turn override `punkd`'s `PUNK_*` defaults; REST calls don't use those defaults.
- **Startup & Shutdown**: [`cmd/punkd/main.go`](../cmd/punkd/main.go) runs migrations on a plain `pgx.Connect` before creating the `pgxpool` with `pgxvec.RegisterTypes` (avoiding type-lookup errors before `CREATE EXTENSION vector` exists), falls back to `memory.Store` when `DATABASE_URL` is unset, and shuts down gracefully on `SIGINT`/`SIGTERM`.
- **Testing Strategy** ([docs/testing.md](testing.md), [ADR-0009](adr/0009-layered-testing-with-property-based-tests.md)):
  - `internal/domain`: property tests for the typed values (`Scope`, `Embedding`, `Fact` JSON, `CallerContext.Merge`).
  - `internal/store/storetest`: one store contract, examples plus a model-based property test, run by `internal/store/memory` and by `internal/store/postgres` (gated by `TEST_DATABASE_URL`).
  - `internal/service`: example and property tests against `memory.Store` + `embedder.LocalHash`.
  - `internal/embedder`, `internal/api`: HTTP client/server tests run in-process via `http.RoundTripper` + `httptest.NewRecorder` (no loopback socket required); a property test checks the HTTP adapter answers exactly as the service does.
  - `internal/mcpserver`: tool tests over `mcp.NewInMemoryTransports()`.
  - `e2e/` (build tag `e2e`): the real `punkd` and `punk-mcp` binaries over stdio and Streamable HTTP.
