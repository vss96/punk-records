# ADR-0011: Exact Dedup Search and a Guarded HNSW Path for Cascade Search

- **Status**: Accepted (amends [ADR-0006](0006-fact-lifecycle-dedup-supersede-and-ttl.md), [ADR-0007](0007-pgvector-hnsw-iterative-scan-and-literal-dim-predicate.md))
- **Date**: 2026-12-13

## Context

The PostgreSQL store contract's model-based test (`TestStoreContract/MatchesModel`) failed now and then. rapid shrank one failure to two steps: a new company stores one fact, `[1,0,0,0]`, in a team; `FindSimilarInScope` on that team with query `[1,1,0,0]` (similarity 0.7071, floor 0.204, limit 1) returns nothing. A brute-force search cannot miss it.

The cause is the partial HNSW index from [ADR-0003](0003-pgvector-unconstrained-column-and-partial-hnsw-index.md) when it holds many identical vectors:

1. **Duplicate islands.** `pgvector` folds up to 10 identical vectors into one graph element. With hundreds of copies of a vector, those elements sit at distance 0 from each other and fill each other's neighbour lists, so they keep no edges to other vectors. The graph splits into one island per distinct vector, and a search never leaves the island it starts on. In a test database with about 20,000 active 4-dimensional facts built from 15 distinct vectors, an unfiltered walk from `[1,0,0,0]` reached 2,306 rows, every one of them `[1,0,0,0]`; from `[1,1,0,0]` it reached 1,067 copies of `[1,1,0,0]`. Raising `hnsw.max_scan_tuples`, `hnsw.scan_mem_multiplier`, or `hnsw.ef_search`, switching to `strict_order`, or rebuilding the index did not help: about half of all facts could not be found by a search of their own scope with their own vector.
2. **The planner picks the path.** A single-scope search can be answered by the scope's btree index plus an exact sort, or by the HNSW index. Which one PostgreSQL chooses depends on statistics and the plan cache, so the same search was exact in one run and through HNSW in the next. That made the failure intermittent: it reproduced every time while rapid shrank it, then not at all on replay.

Identical embeddings are not only a test artifact. Tenants storing the same text get the same vector, especially with the `localhash` provider. One duplicate-heavy tenant also lowers HNSW recall for every other tenant on the same index: in a measurement on random 8-dimensional vectors, recall@5 dropped from 1.0 on a clean index to 0.68–0.76 on one shared with duplicate-heavy data.

## Decision

1. **`FindSimilarInScope` is always exact.** Dedup decides whether a write is a duplicate, so it must not miss a match. The scope's visible facts are collected through the btree indexes in a `MATERIALIZED` CTE (which has no `ORDER BY` the HNSW index could serve) and ranked by exact distance. `TestSearchesCanUseHNSWIndexUnderGenericPlans` asserts its plan never uses the HNSW index, even with sorts and sequential scans disabled.
2. **`SearchCascade` picks a path per scope, by size.** Each branch counts the scope's matching facts, capped at `exactSearchMaxFacts + 1`. A scope at or below the threshold is ranked exactly, as in dedup. A larger scope takes its top `perScopeLimit` through the HNSW index, as in [ADR-0007](0007-pgvector-hnsw-iterative-scan-and-literal-dim-predicate.md). The threshold defaults to 1,000 (`postgres.DefaultExactSearchMaxFacts`) and is set with `postgres.WithExactSearchMaxFacts` or `PUNK_EXACT_SEARCH_MAX_FACTS`.
3. **Fallback when HNSW comes up short.** If the HNSW branch returns fewer than `perScopeLimit` rows while the scope holds more matching facts than the threshold, HNSW missed some, and the branch is answered exactly instead.
4. **One query, one path executed.** The choice is a `CASE` over uncorrelated subqueries, which PostgreSQL evaluates once, as a one-time filter, so the path not taken never runs and there is no extra round trip.

## Rationale & Trade-offs

- **Pros**:
  - Dedup is exact whatever the index or the plan cache does.
  - Small scopes, which are most scopes, are searched exactly, cheaply, and the same way every time, so the model-based test is deterministic again.
  - Large scopes keep HNSW, including ADR-0007's protection against crowding.
  - A short HNSW result, the symptom of a scope's facts sitting on an unreachable island, is caught and corrected.
- **Cons / Trade-offs**:
  - The fallback only catches *short* results. A large scope can still get a full set of results that are not the best ones when the index is degraded by duplicates. Keeping identical vectors from accumulating would address that at the source; it is not done here.
  - Exact search costs grow with scope size. The threshold bounds the exact path for cascade search; dedup has no such bound, but it reads one scope through its btree index.
  - Each cascade branch runs a capped count before its search.

## Alternatives Considered

- **Exact search everywhere**: Simplest and always correct, but gives up HNSW for large scopes, which ADR-0003 and ADR-0007 chose it for.
- **Tuning `hnsw.ef_search`, `hnsw.max_scan_tuples`, or `strict_order`**: Measured; none of them reaches an island the graph has no edges to.
- **Only changing the tests** (fresh schema per run, fewer duplicate vectors): Stops the flake but leaves dedup able to miss duplicates in production.

## Testing

- The shared store contract, including the model-based test, runs with the default threshold, so its small scopes take the exact path.
- The HNSW-path tests open a store with threshold 0 and sorts disabled, so every non-empty scope goes through HNSW. Where they fill an HNSW index with unusual data they use a dimension of their own, so the index other tests share stays clean, and they check which path ran with `EXPLAIN ANALYZE` on the store's own cascade query.
- `TestHNSWPathDoesNotCrowd` runs the shared crowding check from ADR-0007. Its team holds fewer facts than the per-scope limit, so the team branch ends in the exact fallback.
- `TestHNSWPathAnswersACrowdedTeam` gives the team enough facts to fill the per-scope limit next to 120 closer company facts, and checks that the HNSW index answers the team branch and the exact path never runs.
- `TestHNSWPathFallsBackWhenTheIndexComesUpShort` makes the HNSW branch come up short on purpose (200 noise facts beside the query, `hnsw.max_scan_tuples=1`, `hnsw.ef_search=1`), and checks that the exact path runs and the results match exact search, whatever graph pgvector builds.
- `TestHNSWPathFallsBackWhenTheIndexMissesFacts` builds a duplicate-heavy index and checks both searches still find the one fact. It is the end-to-end regression for the original failure, and logs whether HNSW alone missed the fact.
- `TestExactSearchMaxFactsAtTheInt64Limit` checks the largest threshold still works: the query adds 1 to it in its capped count, so the store caps it at `math.MaxInt64 - 1`.
- `TestHNSWPathRecall` measures the HNSW path's recall@5 on distinct random vectors (in its own dimension) against the exact `FindSimilarInScope`, and requires at least 0.9.

## References

- [`internal/store/postgres/postgres.go`](../../internal/store/postgres/postgres.go) (`similarSQL`, `cascadeSQL`, `WithExactSearchMaxFacts`)
- [`internal/store/postgres/postgres_integration_test.go`](../../internal/store/postgres/postgres_integration_test.go)
- [ADR-0003](0003-pgvector-unconstrained-column-and-partial-hnsw-index.md), [ADR-0006](0006-fact-lifecycle-dedup-supersede-and-ttl.md), [ADR-0007](0007-pgvector-hnsw-iterative-scan-and-literal-dim-predicate.md)
