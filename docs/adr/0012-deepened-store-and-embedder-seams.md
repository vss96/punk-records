# ADR-0012: Deepened Store, Embedder, and HTTP Client Seams

- **Status**: Accepted (amends [ADR-0002](0002-weighted-upward-cascade-per-scope-retrieval.md), [ADR-0004](0004-pluggable-embedding-providers.md), [ADR-0008](0008-typed-domain-values.md))
- **Date**: 2026-12-13

## Context

Even after introducing typed domain values ([ADR-0008](0008-typed-domain-values.md)) and tenant-scoped fact access ([ADR-0010](0010-company-scoped-fact-access-and-team-default-listing.md)), four structural seams remained shallower than needed:

1. **Unvalidated vectors on the `embedder` interface**: `embedder.Provider.Embed` returned raw `([]float32, error)`, requiring callers to invoke the `embedder.Embed` wrapper function to get a `domain.Embedding`. `internal/embedder` also imported `internal/config`, coupling a low-level provider package to daemon configuration, while `openai`, `gemini`, and `ollama` duplicated blank-text validation and JSON HTTP POST boilerplate.
2. **Duplicate vector-search entry points on `store.Store`**: `FindSimilarInScope` and `SearchCascade` ran identical single-scope vs multi-scope top-K cosine similarity queries across both `memory.Store` and `postgres.Store`.
3. **UUID-chattery org methods and missing `Close()` on `store.Store`**: Every org mutation, listing, and `ResolveContext` in `service.Service` made up to three sequential `Get*BySlug` round-trips across the store seam, leaving `Service` full of pass-through slug-to-UUID plumbing and forcing `cmd/punkd` to track a separate `closeStore` closure outside `store.Store`.
4. **Partial HTTP client parity**: `api.Client` lacked `ListCompanies`, `ListUnits`, `ListTeams`, and `ListFunctions`, and dropped `User`, `SessionID`, and `Agent` on `ListFacts`/`GetFact`/`ArchiveFact` instead of sending symmetric `X-Punk-*` headers.

## Decision

1. **Make `embedder.Embedder` return `domain.Embedding` directly**:
   - Replace `embedder.Provider` + `embedder.Embed(...)` with `embedder.Embedder` whose `Embed(ctx, text, task)` returns `(domain.Embedding, error)`.
   - Hide the raw float-slice contract behind an unexported `rawProvider` interface and `wrapProvider` wrapper, which trims input text, rejects blank text as `domain.ErrInvalidInput`, and constructs/validates `domain.Embedding` in one place.
   - Share an unexported `postJSON` helper across HTTP providers (preserving `x-goog-api-key` header auth on Gemini) and replace `NewFromConfig(config.ServerConfig)` with `embedder.New(embedder.Config)` so `internal/embedder` has zero dependency on `internal/config`.
2. **Deepen `store.Store` around canonical slugs, unified search, and lifecycle**:
   - Unify `FindSimilarInScope` and `SearchCascade` into `Store.Search(ctx, store.SearchQuery)` plus a `store.SimilarInScopeQuery(...)` builder using `domain.UniformScopeWeights()`. The builder sets `SearchQuery.Exact`, so dedup stays exact and never goes through HNSW ([ADR-0011](0011-exact-dedup-and-guarded-hnsw-cascade-search.md)); other searches keep ADR-0011's size-guarded HNSW path with its exact fallback.
   - Key org operations (`UpsertUnit`, `ListUnits`, `UpsertTeam`, `ListTeams`, `UpsertFunction`, `ListFunctions`, `GetOrgHierarchy`) by canonical slug, and move `ResolveContext(ctx, domain.CallerContext)` behind `store.Store` (one `LEFT JOIN` SQL query in `postgres.Store`, one `RLock` in `memory.Store`), removing the four `Get*BySlug` methods from `Store`.
   - Enforce identical trimmed-slug validation (`store.RequireTrimmed`, `store.CheckTeamUnit`) and non-nil empty list returns in both adapters, verified by the shared `storetest` contract.
   - Add `Close() error` to `store.Store` so `cmd/punkd` manages lifecycle uniformly through the seam.
3. **Simplify `service` and enforce full HTTP client/server parity**:
   - Move `ListFactsInput` parsing (`parseListFacts`) into `internal/service/request.go` and delegate org operations straight to `s.store`.
   - Add `api.SetContextHeaders` (exact inverse of `api.ContextFromHeaders`, verified by a property test), propagate context headers from `*api.Client`, add `ListCompanies`/`ListUnits`/`ListTeams`/`ListFunctions` to `*api.Client`, and enforce full 14-method parity between `*service.Service` and `*api.Client` at compile time.

## Rationale & Trade-offs

- **Pros**:
  - Callers cannot obtain an unvalidated `[]float32` vector from any `embedder.Embedder`.
  - Context resolution drops from up to 3 database round-trips to 1 SQL query, and `store.Store` shrinks from 19 to 16 methods while covering more behavior atomically.
  - `*service.Service` and `*api.Client` now expose an identical 14-method Go surface, checked at compile time.
- **Cons / Trade-offs**:
  - Keeping `internal/embedder` independent of `internal/config` requires `cmd/punkd/main.go` to map `config.ServerConfig` fields into `embedder.Config`.
  - Org-method input validation now lives in the store adapters (via shared `store.RequireTrimmed` / `store.CheckTeamUnit` helpers) rather than solely in `service.Service`.

## References

- [`internal/embedder/embedder.go`](../../internal/embedder/embedder.go)
- [`internal/store/store.go`](../../internal/store/store.go), [`internal/store/validate.go`](../../internal/store/validate.go)
- [`internal/store/memory/org.go`](../../internal/store/memory/org.go), [`internal/store/postgres/org.go`](../../internal/store/postgres/org.go)
- [`internal/service/service.go`](../../internal/service/service.go), [`internal/service/request.go`](../../internal/service/request.go)
- [`internal/api/client.go`](../../internal/api/client.go), [`internal/api/server.go`](../../internal/api/server.go)
