# ADR-0014: Supersede Only Within the Same Scope

- **Status**: Accepted (amends [ADR-0006](0006-fact-lifecycle-dedup-supersede-and-ttl.md), [ADR-0010](0010-company-scoped-fact-access-and-team-default-listing.md))
- **Date**: 2026-12-21

## Context

[ADR-0006](0006-fact-lifecycle-dedup-supersede-and-ttl.md) keeps near-duplicate detection in the exact target scope so that a `team` fact cannot supersede a `company` fact. An explicit `supersedes_fact_id` skipped that rule: `Store.InsertFact` checked only the company and the status. A team-scoped fact could therefore retire a company-wide fact, or a sibling team's, and everyone who relied on it lost it without seeing the replacement. The easiest way to do so was by accident, because a new fact defaults to `team` scope.

## Decision

1. **A fact can be superseded only by a new fact in its exact scope**: the same `scope_type` and the same team, unit, or function. This holds for explicit and automatic supersedes alike.
2. **Any other scope is `ErrInvalidInput` (`400`)** and stores nothing. It is reported before the target's status, because a retry could never succeed.
3. **The check lives in the store** (`store.CheckSupersedable`), inside the insert's transaction and shared by both adapters, and the store contract covers every pair of scopes.
4. **Archive by ID stays company-wide**, as ADR-0010 left it.

## Rationale & Trade-offs

- **Pros**:
  - The replacement is always visible to everyone who saw the original.
  - One rule for both ways of superseding, and the one the usage guide already asked callers to follow.
- **Cons / Trade-offs**:
  - **Breaking change** for callers that superseded across scopes. Moving a fact to another scope now takes two calls: store it there, then archive the original.
  - This prevents mistakes, not misuse: a caller can still name another team's scope in its context, or archive the fact.

## Alternatives Considered

- **Allow any scope on the caller's path, and restrict archive the same way**: still lets a team replace a company fact with one only that team sees, and makes archive require team context.
- **Keep the behaviour and document it**: leaves the accidental case, which is the likely one.

## References

- [`internal/store/validate.go`](../../internal/store/validate.go) (`CheckSupersedable`)
- [`internal/store/storetest/storetest.go`](../../internal/store/storetest/storetest.go) (`testSupersede`)
