# ADR-0007: `pgvector` HNSW Iterative Scan and Literal Dimension Predicate

- **Status**: Accepted (amends [ADR-0002](0002-weighted-upward-cascade-per-scope-retrieval.md), [ADR-0003](0003-pgvector-unconstrained-column-and-partial-hnsw-index.md))
- **Date**: 2026-12-12

## Context

[ADR-0002](0002-weighted-upward-cascade-per-scope-retrieval.md) promised that running a per-scope `ORDER BY distance LIMIT perScopeLimit` branch inside `UNION ALL` prevents a large `company` corpus from crowding out `team` facts while using the partial HNSW expression index from [ADR-0003](0003-pgvector-unconstrained-column-and-partial-hnsw-index.md) (`WHERE embedding_dim = <dim> AND status = 'active'`).

Reviewing those two ADRs together exposed two PostgreSQL + `pgvector` behaviors that break that guarantee:

1. **HNSW post-filter starvation**: Because `idx_facts_embedding_hnsw_<dim>` covers all active rows of that dimension across all scopes and companies, a standard `pgvector` HNSW scan fetches `hnsw.ef_search` nearest candidates (40 by default) from the global graph *before* applying `WHERE company_id = ... AND scope_type = 'team' AND team_id = ...`. When a company (or other tenants) has >40 vectors closer to the query than the team's vectors, the team branch returns fewer than `perScopeLimit` rows — or zero rows — reproducing corpus crowding inside the index scan itself.
2. **Generic cached-plan partial-index drop**: Both `FindSimilarInScope` and `SearchCascade` previously bound `AND f.embedding_dim = $4` as a query parameter while casting `::vector(<dim>)` as a literal. Once `pgx`/PostgreSQL switches a prepared statement to a generic cached plan (after ~5 executions), the planner can no longer prove `$4` equals the partial index constant `WHERE embedding_dim = <dim>`, causing PostgreSQL to abandon the partial HNSW index in favor of a sequential scan.

## Decision

1. **Check `pgvector` version and enable `hnsw.iterative_scan = 'relaxed_order'` on `0.8+`**: In `postgres.New`, query `pg_extension.extversion` for `vector` on the bootstrap connection (`supportsIterativeScan`). When `pgvector` is `0.8` or newer, execute `SET hnsw.iterative_scan = 'relaxed_order'` in `poolCfg.AfterConnect` after `pgxvec.RegisterTypes`. When `pgvector` is older than `0.8`, log a startup warning noting the reduced crowding guarantee and skip the `SET` (PostgreSQL can accept an unknown `hnsw.*` setting as an inert custom GUC placeholder without raising an error, so version detection cannot rely on `SET` failing).
2. **Rely on outer exact re-sort**: `relaxed_order` permits minor distance-order relaxation across iterative HNSW expansion batches; both `FindSimilarInScope` and `SearchCascade` already compute exact cosine similarity (`1.0 - (f.embedding::vector(<dim>) <=> $1::vector(<dim>))`) and re-sort in the outer query (`ORDER BY k.similarity DESC` / `ORDER BY final_score DESC`), restoring strict ranking order among retrieved candidates.
3. **Inline validated literal `embedding_dim`**: Replace `AND f.embedding_dim = $4` with the validated integer literal `AND f.embedding_dim = <dim>` (matching the already-inlined `::vector(<dim>)` cast) in `FindSimilarInScope` and `SearchCascade` so both custom and generic cached plans always prove partial-index applicability.
4. **Regression coverage**: Guard iterative-scan non-crowding in the shared store contract (`BroadScopesDoNotCrowdOutNarrowOnes` in `internal/store/storetest`) by seeding 120 closer `company` vectors (3× default `ef_search`) alongside 2 slightly further `team` vectors and running 10 consecutive iterations (>5 generic-plan threshold), and guard partial-index eligibility under generic plans in `TestSearchesCanUseHNSWIndexUnderGenericPlans` (`EXPLAIN (GENERIC_PLAN)` on `FindSimilarInScope` and `SearchCascade`).

## Rationale & Trade-offs

- **Pros**:
  - Restores ADR-0002's non-crowding guarantee under HNSW indexing without creating an explosion of per-team or per-company HNSW indexes.
  - Preserves prepared-statement caching in `pgx` while keeping the partial expression HNSW index usable across repeated queries.
- **Cons / Trade-offs**:
  - When a queried scope legitimately contains *fewer* than `perScopeLimit` total facts (very common for small teams), iterative HNSW scan continues expanding the graph up to `hnsw.max_scan_tuples` (default `20,000` in `pgvector` 0.8) before concluding no more matching tuples exist. At tens of thousands of facts this remains sub-millisecond to low-single-digit milliseconds; if tables grow into the millions, tuning `hnsw.max_scan_tuples` or partitioning HNSW indexes by `company_id` / `scope_type` may become worthwhile.

## Alternatives Considered

- **Raising static `hnsw.ef_search` (e.g., to 500)**: Rejected because any fixed `ef_search` still starves once `company` facts exceed that constant, while slowing down every query even when enough matches are found immediately.
- **Separate HNSW indexes per `scope_type` (4 partial indexes per dimension)**: Reduces cross-scope crowding (e.g., `company` crowding `team`), though cross-team crowding within the `team` index (or cross-company crowding) would still require `hnsw.iterative_scan`. Kept as a future optimization if `max_scan_tuples` becomes a bottleneck.
- **Disabling `pgx` statement caching (`QueryExecModeSimpleProtocol`)**: Fixes `$4` partial-index matching at the cost of re-parsing/re-planning every SQL query; inlining the already-validated `dimLiteral` fixes the root mismatch with zero protocol overhead.

## References

- [`internal/store/postgres/postgres.go`](../../internal/store/postgres/postgres.go) (`New`, `supportsIterativeScan`, `FindSimilarInScope`, `SearchCascade`)
- [`internal/store/storetest/storetest.go`](../../internal/store/storetest/storetest.go) (`BroadScopesDoNotCrowdOutNarrowOnes`)
- [`internal/store/postgres/postgres_integration_test.go`](../../internal/store/postgres/postgres_integration_test.go) (`TestSearchesCanUseHNSWIndexUnderGenericPlans`)
- [ADR-0002](0002-weighted-upward-cascade-per-scope-retrieval.md)
- [ADR-0003](0003-pgvector-unconstrained-column-and-partial-hnsw-index.md)
