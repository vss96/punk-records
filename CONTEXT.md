# Punk Records — Domain Context

This document defines the ubiquitous domain language, structural invariants, and package map for **Punk Records**, an embedding-backed knowledge store shared across agent sessions.

## Ubiquitous Domain Language

| Term | Definition | Source |
| --- | --- | --- |
| **Company** | Top-level tenant organization identified by a unique `slug` (e.g., `acme`). All units, teams, functions, and facts are isolated within a company. | [`internal/domain/org.go`](internal/domain/org.go) |
| **Unit** | A grouping of teams inside a company (e.g., `payments`, `growth`). | [`internal/domain/org.go`](internal/domain/org.go) |
| **Team** | A working team belonging to exactly one `Unit` within a `Company` (e.g., `checkout` under `payments`). | [`internal/domain/org.go`](internal/domain/org.go) |
| **Function** | A cross-cutting discipline scoped to a `Company` (e.g., `engineering`, `product`, `ops`) that spans across units. | [`internal/domain/org.go`](internal/domain/org.go) |
| **ScopeType** | The organizational level a fact belongs to: `team`, `unit`, `function`, or `company`. | [`internal/domain/fact.go`](internal/domain/fact.go) |
| **Fact** | An atomic piece of organizational knowledge stored with its vector embedding, `ScopeType`, provenance (`SourceSessionID`, `SourceAgent`, `CreatedBy`), `Tags`, `Confidence`, `FactStatus`, and optional `ExpiresAt`. | [`internal/domain/fact.go`](internal/domain/fact.go) |
| **CallerContext** | Organizational slugs (`CompanySlug`, `TeamSlug`, `UnitSlug`, `FunctionSlug`) and provenance (`User`, `SessionID`, `Agent`) passed via env defaults, `X-Punk-*` headers, or per-call arguments. | [`internal/domain/org.go`](internal/domain/org.go) |
| **ResolvedContext** | Validated UUIDs and canonical slugs resolved from a `CallerContext` against the store. | [`internal/domain/org.go`](internal/domain/org.go) |
| **Weighted Upward Cascade** | Default search strategy that queries top-K active facts from every scope along the caller's path (`team`, `unit`, `function`, `company`) and ranks by `cosine_similarity * scope_weight`. | [`internal/service/service.go`](internal/service/service.go) |
| **ScopeWeights** | Multiplicative ranking weights per scope. Defaults: `team=1.00`, `unit=0.90`, `function=0.85`, `company=0.78`. | [`internal/domain/fact.go`](internal/domain/fact.go) |
| **DedupMode** | Near-duplicate behavior on write when an active fact in the same scope has cosine similarity `>= 0.92`: `allow` (default), `skip`, or `supersede`. | [`internal/domain/fact.go`](internal/domain/fact.go) |
| **FactStatus** | Lifecycle state of a fact: `active`, `superseded`, or `archived`. Only `active`, non-expired facts appear in searches and listings. | [`internal/domain/fact.go`](internal/domain/fact.go) |

## Core Invariants

1. **Strict Single-Scope Facts**: Every fact belongs to exactly one `ScopeType`. Database constraint `chk_fact_scope_columns` (and matching validation in `memory.Store`) enforces:
   - `team` → only `team_id` is non-null
   - `unit` → only `unit_id` is non-null
   - `function` → only `function_id` is non-null
   - `company` → `team_id`, `unit_id`, and `function_id` are all null
2. **Composite Company Isolation**: `teams` reference `units(company_id, id)` and `facts` reference `teams(company_id, id)`, `units(company_id, id)`, and `functions(company_id, id)` via composite foreign keys so cross-company references are impossible.
3. **Automatic `Team → Unit` Derivation**: When a `CallerContext` specifies `TeamSlug`, `Service.ResolveContext` resolves the team's parent `UnitID` and `UnitSlug` automatically. If `UnitSlug` is also supplied and disagrees with the team's unit, `ErrInvalidInput` is returned.
4. **Embedding Model & Dimension Isolation**: Every stored fact records `embedding_model` and `embedding_dim`. Searches filter to rows matching the active embedder's `Model()` and `Dimensions()` so incompatible vector spaces are never compared.
5. **Non-Zero Finite Vectors**: `embedder.ValidateVector` rejects empty vectors, dimension mismatches, `NaN`/`Inf` values, and zero-L2-norm vectors before persistence or querying (preventing `NaN` cosine distances in `pgvector`).
6. **Immutable Supersede Trail**: Superseding a fact executes inside a single transaction (`Store.InsertFact` with `supersedeID`), inserting the new fact and marking the prior fact `status = 'superseded'` with `superseded_by = new.id`.

## Package & Entrypoint Map

| Path | Responsibility |
| --- | --- |
| [`cmd/punkd/main.go`](cmd/punkd/main.go) | Daemon entrypoint: loads config, initializes embedder + Postgres/memory store, serves REST API + `/mcp` Streamable HTTP MCP endpoint. |
| [`cmd/punk-mcp/main.go`](cmd/punk-mcp/main.go) | Stdio MCP entrypoint: forwards MCP tool calls over HTTP to `punkd`; logs strictly to `os.Stderr`. |
| [`internal/domain/`](internal/domain/) | Pure domain structs, enums (`ScopeType`, `FactStatus`, `DedupMode`), default weights, and sentinel errors (`ErrNotFound`, `ErrInvalidInput`, `ErrConflict`, `ErrUnauthorized`). |
| [`internal/config/config.go`](internal/config/config.go) | Environment variable loading for `punkd` (`ServerConfig`) and `punk-mcp` (`MCPClientConfig`). |
| [`internal/embedder/`](internal/embedder/) | `Provider` interface, vector validation, and `openai`, `gemini`, `ollama`, and `localhash` implementations. |
| [`internal/store/store.go`](internal/store/store.go) | Persistence interface (`Store`) and query structs (`ListFilter`, `SimilarScopeQuery`, `CascadeSearchQuery`). |
| [`internal/store/postgres/`](internal/store/postgres/) | PostgreSQL + `pgvector` store, bootstrap migration runner, partial HNSW index setup, and per-scope `UNION ALL` cascade query. |
| [`internal/store/memory/`](internal/store/memory/) | Thread-safe in-memory `Store` implementation for tests and zero-DB local development. |
| [`internal/service/`](internal/service/service.go) | Core business logic: context resolution, embedding orchestration, similarity deduplication, supersede transactions, and weighted cascade search. |
| [`internal/api/`](internal/api/) | HTTP REST server (`Server`), Bearer auth middleware, `X-Punk-*` header extraction, JSON error mapping, and typed HTTP `Client`. |
| [`internal/mcpserver/`](internal/mcpserver/server.go) | MCP server exposing `search_facts`, `store_fact`, `list_facts`, `archive_fact`, and `get_org_hierarchy` over a shared `Backend` interface. |
| [`migrations/`](migrations/) | Embedded SQL schema (`001_init.sql`) and `embed.FS` package. |
