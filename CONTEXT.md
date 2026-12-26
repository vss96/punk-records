# Punk Records — Domain Context

This document defines the ubiquitous domain language, structural invariants, and package map for **Punk Records**, an embedding-backed knowledge store shared across agent sessions.

## Ubiquitous Domain Language

| Term | Definition | Source |
| --- | --- | --- |
| **Company** | Top-level tenant organization identified by a unique `slug` (e.g., `acme`). All units, teams, functions, and facts are isolated within a company. | [`internal/domain/org.go`](internal/domain/org.go) |
| **Unit** | A grouping of teams inside a company (e.g., `payments`, `growth`). | [`internal/domain/org.go`](internal/domain/org.go) |
| **Team** | A working team belonging to exactly one `Unit` within a `Company` (e.g., `checkout` under `payments`). | [`internal/domain/org.go`](internal/domain/org.go) |
| **Function** | A cross-cutting discipline scoped to a `Company` (e.g., `engineering`, `product`, `ops`) that spans across units. | [`internal/domain/org.go`](internal/domain/org.go) |
| **ScopeType** | The organizational level a fact belongs to: `team`, `unit`, `function`, or `company`. Parsed from input with `ParseScopeType`. | [`internal/domain/scope.go`](internal/domain/scope.go) |
| **Scope** | One concrete place a fact lives: a `ScopeType` plus the team, unit, or function ID it names (none for `company`). Built only by `TeamScope`/`UnitScope`/`FunctionScope`/`CompanyScope` or `ScopeFromColumns`, so it always obeys the single-scope rule. Comparable with `==`. | [`internal/domain/scope.go`](internal/domain/scope.go) |
| **Embedding** | A validated vector plus the model that produced it. Built only by `NewEmbedding`, so it is never empty, wrongly sized, non-finite, or zero. Two embeddings are `Comparable` only when model and dimension match. | [`internal/domain/embedding.go`](internal/domain/embedding.go) |
| **Fact** | An atomic piece of organizational knowledge, as read back from a store: its `Scope` (and `ScopeSlug`), content, provenance (`SourceSessionID`, `SourceAgent`, `CreatedBy`), `Tags`, `Confidence`, `FactStatus`, embedding model and dimension, and optional `ExpiresAt`. Carries no vector. | [`internal/domain/fact.go`](internal/domain/fact.go) |
| **NewFact** | The write model: everything a store needs to insert a fact, including its `Scope` and `Embedding`. | [`internal/domain/fact.go`](internal/domain/fact.go) |
| **Source** | Evidence for a fact, given when it is stored: a file (`Repo`, `Path`, `Commit`) or a `URL`. Parsed by `ParseSource`, which normalises the repository to `host/path`. Never opened by `punkd`, and never changed. | [`internal/domain/source.go`](internal/domain/source.go) |
| **Verification** | A claim that someone checked a fact and it still holds: `LastVerifiedAt`, `LastVerifiedBy`, `LastVerifiedAgent`, and, where known, the commit per repository (`LastVerifiedCommits`). Only the latest is kept. | [`internal/domain/fact.go`](internal/domain/fact.go) |
| **Confidence** | How sure the author is of a fact, in `(0, 1]`. `ParseConfidence` maps an unset `0` to the default `1`. | [`internal/domain/fact.go`](internal/domain/fact.go) |
| **CallerContext** | Organizational slugs (`CompanySlug`, `TeamSlug`, `UnitSlug`, `FunctionSlug`) and provenance (`User`, `SessionID`, `Agent`) passed via env defaults, `X-Punk-*` headers, or per-call arguments. | [`internal/domain/org.go`](internal/domain/org.go) |
| **ResolvedContext** | A `CallerContext` resolved against the store: the company plus an **OrgRef** (ID and canonical slug) for each team, unit, and function present. `Scope(type)` gives the caller's scope at one level; `Path()` gives every scope a search covers. | [`internal/domain/org.go`](internal/domain/org.go) |
| **Weighted Upward Cascade** | Default search strategy that queries top-K active facts from every scope along the caller's path (`team`, `unit`, `function`, `company`) and ranks by `cosine_similarity * scope_weight * verification_weight`, where a never-verified fact weighs `0.95`. | [`internal/service/service.go`](internal/service/service.go) |
| **ScopeWeights** | Multiplicative ranking weights per scope. Defaults: `team=1.00`, `unit=0.90`, `function=0.85`, `company=0.78`. | [`internal/domain/fact.go`](internal/domain/fact.go) |
| **DedupMode** | Near-duplicate behavior on write when an active fact in the same scope has cosine similarity `>= 0.92`: `allow` (default), `skip`, or `supersede`. | [`internal/domain/fact.go`](internal/domain/fact.go) |
| **FactStatus** | Lifecycle state of a fact: `active`, `superseded`, or `archived`. Only `active`, non-expired facts appear in searches and listings. | [`internal/domain/fact.go`](internal/domain/fact.go) |

## Core Invariants

1. **Strict Single-Scope Facts**: Every fact belongs to exactly one `Scope`, and listings (`ListFacts`) always inspect one `Scope` at a time (defaulting to the caller's team). The `Scope` type makes any other shape impossible to build, `Scope.Columns()` is the one mapping to database columns, and database constraint `chk_fact_scope_columns` enforces the same rule underneath:
   - `team` → only `team_id` is non-null
   - `unit` → only `unit_id` is non-null
   - `function` → only `function_id` is non-null
   - `company` → `team_id`, `unit_id`, and `function_id` are all null
2. **Composite Company Isolation**: `teams` reference `units(company_id, id)` and `facts` reference `teams(company_id, id)`, `units(company_id, id)`, and `functions(company_id, id)` via composite foreign keys so cross-company references are impossible. Fact lookups, archives, verifications, and supersedes by ID (`Store.GetFact`, `Store.ArchiveFact`, `Store.VerifyFact`, `Store.InsertFact`) also match on `company_id` in the store, reporting another company's fact as `ErrNotFound`.
3. **Automatic `Team → Unit` Derivation**: When a `CallerContext` specifies `TeamSlug`, `Store.ResolveContext` resolves the team's parent `UnitID` and `UnitSlug` automatically. If `UnitSlug` is also supplied and disagrees with the team's unit, `ErrInvalidInput` is returned.
4. **Embedding Model & Dimension Isolation**: Every stored fact records `embedding_model` and `embedding_dim`. Only `Store.SetEmbedding` changes the embedding of a stored fact (`punk reembed`, [ADR-0023](docs/adr/0023-batches-and-reembedding.md)). Searches filter to rows matching the active embedder's `Model()` and `Dimensions()` so incompatible vector spaces are never compared.
5. **Non-Zero Finite Vectors**: `domain.NewEmbedding` rejects empty vectors, dimension mismatches, `NaN`/`Inf` values, and zero-L2-norm vectors, and every `embedder.Embedder` returns a `domain.Embedding` validated through it, so no invalid vector reaches a store (preventing `NaN` cosine distances in `pgvector`).
6. **Immutable Supersede Trail**: Archiving a superseded fact is `ErrConflict`, so the trail is never overwritten. Superseding a fact executes inside a single transaction (`Store.InsertFact` with `supersedeID`), inserting the new fact and marking the prior fact `status = 'superseded'` with `superseded_by = new.id`. The prior fact must be in the new fact's exact scope, else `ErrInvalidInput` ([ADR-0014](docs/adr/0014-supersede-only-within-the-same-scope.md)). Only an `active` fact can be superseded: superseding a superseded or archived fact is `ErrConflict` and stores nothing, so `superseded_by` is written once and each fact has at most one replacement, even under concurrent writers (the PostgreSQL store locks the prior row with `SELECT ... FOR UPDATE`).
7. **Stores Are Interchangeable**: Every `store.Store` passes the contract in `internal/store/storetest`, including deterministic ordering (`created_at` newest first, then `id`) and the same default limits. See [docs/testing.md](docs/testing.md).

8. **No Recognisable Secrets**: `StoreFactInput.RejectSecrets` returns `ErrInvalidInput` when the content, summary, tags, sources, or metadata hold a known credential format or a URL password. `Service.StoreFact` applies it to every write path before the embedder or the store sees the fact, and errors never repeat the value. See [ADR-0015](docs/adr/0015-reject-secrets-on-store.md).
9. **Imports Stay in the Operator's Company**: When `--company` or `PUNK_COMPANY` is set, `punk import` rejects the whole file, before storing anything, if any fact resolves to another company, unless `--allow-cross-company` is passed. With no company set, facts choose their own. This is a check in the CLI, not in `punkd`.
10. **Verification Is Explicit**: Only `Store.VerifyFact` marks a fact verified; storing, deduplicating, and importing never do. It needs an active, unexpired fact, else `ErrConflict`, and leaves `UpdatedAt` alone. The unverified weight is a smaller step than any between the default scope weights, so it never reverses scope order between equally similar facts, and duplicate detection ignores it. See [ADR-0017](docs/adr/0017-fact-sources-and-verification.md).

## Package & Entrypoint Map

| Path | Responsibility |
| --- | --- |
| [`cmd/punkd/main.go`](cmd/punkd/main.go) | Daemon entrypoint: loads config, initializes embedder + Postgres/memory store, serves REST API + `/mcp` Streamable HTTP MCP endpoint. |
| [`cmd/punk-mcp/main.go`](cmd/punk-mcp/main.go) | Stdio MCP entrypoint: forwards MCP tool calls over HTTP to `punkd`; logs strictly to `os.Stderr`. |
| [`cmd/punk/main.go`](cmd/punk/main.go) | Operator & developer CLI entrypoint (`doctor`, `init`, `org apply`/`show`, `keys create`/`list`/`revoke`, `review list`/`approve`/`reject`, `search`, `store`, `list`, `get`, `archive`, `verify`, `export`, `import`, `reembed`). |
| [`internal/cli/`](internal/cli/cli.go) | Implementation of the `punk` CLI commands on top of `api.Client`. Text output goes through `printText` ([`text.go`](internal/cli/text.go)), which escapes control, bidi, and invisible characters; JSON, YAML, and exports are written unchanged. `punk verify` reads local checkouts through [`git.go`](internal/cli/git.go), which runs read-only `git` commands without a shell. |
| [`internal/orgsync/`](internal/orgsync/orgsync.go) | Declarative YAML/JSON organization hierarchy parser, validator, applier, and exporter. |
| [`internal/domain/`](internal/domain/) | Pure domain types: typed values (`Scope`, `Embedding`, `Confidence`), enums (`ScopeType`, `FactStatus`, `DedupMode`) with their parsers, `Fact`/`NewFact`, default weights, API keys and what a `Principal` may do ([`key.go`](internal/domain/key.go)), and sentinel errors (`ErrNotFound`, `ErrInvalidInput`, `ErrConflict`, `ErrUnauthorized`, `ErrForbidden`, `ErrEmbeddingFailed`). |
| [`internal/config/config.go`](internal/config/config.go) | Environment variable loading for `punkd` (`ServerConfig`) and `punk-mcp` (`MCPClientConfig`). |
| [`internal/embedder/`](internal/embedder/) | `Embedder` interface (returning validated `domain.Embedding`), `Config`/`New`, and `openai`, `gemini`, `ollama`, and `localhash` implementations. |
| [`internal/store/store.go`](internal/store/store.go) | Persistence interface (`Store`: slug-keyed org ops, `ResolveContext`, `Search`, API keys, `Close`) and query structs (`ListFilter`, `SearchQuery`, `SimilarInScopeQuery`). |
| [`internal/store/postgres/`](internal/store/postgres/) | PostgreSQL + `pgvector` store, bootstrap migration runner, partial HNSW index setup, and per-scope `UNION ALL` cascade query. |
| [`internal/store/memory/`](internal/store/memory/) | Thread-safe in-memory `Store` implementation for tests and zero-DB local development. |
| [`internal/store/storetest/`](internal/store/storetest/) | The store contract every `Store` adapter must pass, including the model-based property test. |
| [`internal/service/`](internal/service/service.go) | Core business logic: request parsing (`request.go`), access checks for the caller (`access.go`), review of proposed facts (`review.go`), context resolution, embedding orchestration, similarity deduplication, supersede transactions, and weighted cascade search. |
| [`internal/api/`](internal/api/) | HTTP REST server (`Server`), Bearer auth middleware, `X-Punk-*` header extraction, JSON error mapping, and typed HTTP `Client`. |
| [`internal/mcpserver/`](internal/mcpserver/server.go) | MCP server exposing `search_facts`, `store_fact`, `list_facts`, `get_fact`, `archive_fact`, `verify_fact`, and `get_org_hierarchy` over a shared `Backend` interface, with server instructions and tool annotations. `format.go` writes the text of fact results. |
| [`internal/eval/`](internal/eval/eval.go), [`cmd/punk-eval/main.go`](cmd/punk-eval/main.go) | Retrieval test set and its scorer (`make eval`). A development tool, not released. See [ADR-0018](docs/adr/0018-retrieval-test-set.md). |
| [`internal/version/`](internal/version/version.go) | Build version metadata populated via `-ldflags` or Go module build info (`--version` output and MCP server version). |
| [`migrations/`](migrations/) | Embedded SQL migrations (`001_init.sql` onwards, applied in order) and `embed.FS` package. |
| [`e2e/`](e2e/) | End-to-end tests over the built `punkd` and `punk-mcp` binaries (build tag `e2e`). |
| [`scripts/docker-smoke-test.sh`](scripts/docker-smoke-test.sh) | Smoke test for the `punkd` container image, run by CI and before each release. |
