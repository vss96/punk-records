# ADR-0002: Weighted Upward Cascade with Per-Scope Top-K Retrieval

- **Status**: Accepted
- **Date**: 2026-12-12

## Context

When an agent solves a task inside a team, the most relevant context is usually in the `team` scope, followed by its `unit`, `function`, and `company`. However:
1. Checking *only* `team` misses valuable unit architecture decisions, function engineering standards, and company policies.
2. Merging all scopes into one flat `ORDER BY embedding <=> query LIMIT 10` query allows a large `company` or `function` corpus to crowd out `team` facts before any scope priority can be applied, and defeats scope-partitioned HNSW index plans.

## Decision

Implement **Weighted Upward Cascade** with **per-scope top-K retrieval** as the default search behavior:
1. `Service.SearchFacts` builds one `store.ScopeTarget` for each active level in the caller's `ResolvedContext` (`team`, `unit`, `function`, `company`), unless `team_only: true` or explicit `scopes` are requested.
2. `Store.SearchCascade` executes a separate `ORDER BY distance LIMIT perScopeLimit` (`limit * 2`) branch per target scope joined via `UNION ALL`.
3. Candidates are filtered against raw `min_similarity` (default `0.20`) before weighting so low-relevance noise in a boosted scope cannot pass the relevance floor.
4. Remaining candidates are scored with `final_score = similarity * scope_weight` using default weights (`team: 1.00`, `unit: 0.90`, `function: 0.85`, `company: 0.78`, overridable per query) and sorted descending to return the top `limit`.

## Rationale & Trade-offs

- **Pros**:
  - Guarantees equally relevant facts rank strictly `team > unit > function > company`, while a highly relevant company/function fact still outranks a weakly relevant team fact.
  - Each `UNION ALL` branch uses PostgreSQL's partial HNSW index independently, keeping latency predictable even as company-wide knowledge grows.
  - `team_only: true` remains a one-flag escape hatch when an agent wants strict team-local answers.
- **Cons / Trade-offs**:
  - Executes up to 4 index probes per search instead of 1 (negligible at typical `perScopeLimit = 20`).
  - Multiplicative weighting (`similarity * scope_weight`) assumes cosine similarity is positive above `min_similarity`; negative similarities are excluded by the `min_similarity` filter.

## Alternatives Considered

- **Team-first fallback** (query `team`, only query `unit`/`function`/`company` if results < K): Rejected because an agent might get weak `team` hits and never see an authoritative `function` or `company` rule.
- **Additive score bonus (`similarity + bias`)**: Rejected because small bonuses break down when similarities cluster tightly, while large bonuses allow irrelevant `team` facts to outrank exact `company` matches.

## References

- [`internal/domain/fact.go`](../../internal/domain/fact.go) (`ScopeWeights`, `DefaultScopeWeights`)
- [`internal/service/service.go`](../../internal/service/service.go) (`SearchFacts`, `buildCascadeTargets`)
- [`internal/store/postgres/postgres.go`](../../internal/store/postgres/postgres.go) (`SearchCascade`)
- [`internal/service/service_test.go`](../../internal/service/service_test.go) (`TestWeightedCascadeOrderingAndHighRelevanceOverride`)
