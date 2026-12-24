# Architecture Decision Records (ADRs)

This directory documents the key architectural decisions made when designing **Punk Records**.

| ID | Title | Status | Date | Summary |
| --- | --- | --- | --- | --- |
| [0001](0001-matrix-org-hierarchy-and-scope-isolation.md) | Matrix Org Hierarchy and Scope Isolation | Accepted | 2026-12-12 | Model orgs as a `company → unit → team` tree plus a cross-cutting `function` axis with composite FK tenant isolation. |
| [0002](0002-weighted-upward-cascade-per-scope-retrieval.md) | Weighted Upward Cascade with Per-Scope Top-K Retrieval | Accepted | 2026-12-12 | Retrieve top-K candidates per active scope via `UNION ALL` and rank by `similarity * scope_weight`. |
| [0003](0003-pgvector-unconstrained-column-and-partial-hnsw-index.md) | Unconstrained `pgvector` Column and Partial Expression HNSW Index | Accepted | 2026-12-12 | Store `embedding vector` without fixed dimension and create partial HNSW expression indexes per active `embedding_dim`. |
| [0004](0004-pluggable-embedding-providers.md) | Pluggable Stdlib HTTP Embedding Providers | Accepted | 2026-12-12 | Define a minimal `embedder.Provider` interface with `TaskType` hints and zero-norm validation across OpenAI, Gemini, Ollama, and `localhash`. |
| [0005](0005-dual-mcp-transport-and-shared-http-backend.md) | Dual MCP Transport and Shared Backend Interface | Accepted | 2026-12-12 | Share `mcpserver.Backend` across `punkd` (`/mcp`) and `punk-mcp` (stdio), using string-ID DTOs and stderr-only logging. |
| [0006](0006-fact-lifecycle-dedup-supersede-and-ttl.md) | Fact Lifecycle, Near-Duplicate Handling, and TTL | Accepted | 2026-12-12 | Support `active`/`superseded`/`archived` states, transactional supersede chains, configurable dedup modes, and soft TTL expiration. |
| [0007](0007-pgvector-hnsw-iterative-scan-and-literal-dim-predicate.md) | `pgvector` HNSW Iterative Scan and Literal Dimension Predicate | Accepted (amends 0002, 0003) | 2026-12-12 | Enable `hnsw.iterative_scan = 'relaxed_order'` on pooled connections and inline literal `embedding_dim` so filtered per-scope queries aren't starved or dropped by generic cached plans. |
| [0008](0008-typed-domain-values.md) | Typed Domain Values: Parse at the Edge, Trust Inside | Accepted (amends 0004) | 2026-12-12 | `Scope` and `Embedding` values that can't be built invalid, separate `NewFact`/`Fact` write and read models, and request parsing once in the service. |
| [0009](0009-layered-testing-with-property-based-tests.md) | Layered Testing with Property-Based Tests | Accepted | 2026-12-12 | Five test layers, `rapid` property tests, one store contract with a model-based test run by every adapter, and end-to-end tests over the real binaries. |
| [0010](0010-company-scoped-fact-access-and-team-default-listing.md) | Company-Scoped Fact Access and Team-Default Listing | Accepted (amends 0001) | 2026-12-13 | Get and archive by ID only within the caller's company (`404` otherwise), enforced in the store query; listings cover one scope, the caller's team by default. |
| [0011](0011-exact-dedup-and-guarded-hnsw-cascade-search.md) | Exact Dedup Search and a Guarded HNSW Path for Cascade Search | Accepted (amends 0006, 0007) | 2026-12-13 | Dedup (`FindSimilarInScope`) is always exact; cascade search uses HNSW only for scopes above a size threshold and falls back to exact when HNSW comes up short, because duplicate vectors split the HNSW graph into islands. |
| [0012](0012-deepened-store-and-embedder-seams.md) | Deepened Store, Embedder, and HTTP Client Seams | Accepted (amends 0002, 0004, 0008) | 2026-12-13 | Return `domain.Embedding` directly from `embedder.Embedder`, move slug-keyed org + `ResolveContext` + `Close` behind `store.Store`, unify `Store.Search`, and enforce full `api.Client` parity. |
| [0013](0013-ollama-task-prompts-and-prompted-model-labels.md) | Ollama Task Prompts and Prompted Model Labels | Accepted (amends 0004) | 2026-12-19 | Add each Ollama retrieval model's documented query/document prompts, store those embeddings under `<model>+prompts-v1` so they never mix with unprompted ones, and let `OLLAMA_TASK_PROMPTS=false` keep the old behaviour. |
| [0014](0014-supersede-only-within-the-same-scope.md) | Supersede Only Within the Same Scope | Accepted (amends 0006, 0010) | 2026-12-21 | A fact can be superseded only by a new fact in its exact scope (`400` otherwise), in line with automatic dedup; archive by ID stays company-wide. |
| [0015](0015-reject-secrets-on-store.md) | Reject Secrets on Store | Accepted | 2026-12-22 | `StoreFact` rejects facts holding a known credential format or a URL password (`400`) before embedding; the error names the field and kind, never the value. |

## Convention

Each ADR is immutable once accepted (future changes supersede rather than silently rewrite history) and follows a consistent structure: **Status**, **Date**, **Context**, **Decision**, **Rationale & Trade-offs**, **Alternatives Considered**, and **References**.
