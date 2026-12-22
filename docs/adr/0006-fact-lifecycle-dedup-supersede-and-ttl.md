# ADR-0006: Fact Lifecycle, Near-Duplicate Handling, and TTL

- **Status**: Accepted
- **Date**: 2026-12-12

## Context

In long-lived multi-session agent workflows, stored facts quickly decay or duplicate if left append-only:
- Repeated agent runs rediscover and re-store identical facts.
- Architecture changes make older facts wrong, while hard-deleting them erases audit provenance (`superseded_by`, `source_session_id`).
- Short-lived operational facts (maintenance windows, temporary flags) should expire automatically without manual cleanup.

## Decision

1. **Three-state lifecycle (`FactStatus`)**:
   - `active`: returned in searches and listings.
   - `superseded`: replaced by a newer fact via `superseded_by` UUID pointer; excluded from active queries while preserving history.
   - `archived`: explicitly retired via `ArchiveFact`; excluded from active queries. A `superseded` fact can't be archived (`409`), so it keeps showing that it was replaced.
2. **Atomic supersede**: Passing `supersedes_fact_id` (or auto-superseding) runs inside one transaction in `Store.InsertFact`, verifying `company_id` ownership and updating the prior fact's `status` and `superseded_by` atomically. Only an `active` fact can be superseded; a `superseded` or `archived` one is `ErrConflict` (`409`) and nothing is stored. The PostgreSQL store locks the prior fact (`SELECT ... FOR UPDATE`) in the same transaction, after the insert, so of concurrent supersedes of one fact (including two `dedup_mode: supersede` writes matching it) exactly one wins and the others get `ErrConflict`. The losers are not retried: a write whose `dedup_mode: supersede` match was retired after its similarity search gets `ErrConflict` naming that match, and the caller decides whether to search again or store anyway.
3. **Near-duplicate detection in exact target scope**: Before inserting, `Service.StoreFact` queries `FindSimilarInScope` at similarity `>= 0.90` (always returned in `similar_existing`). At similarity `>= 0.92`, `dedup_mode` controls behavior:
   - `allow` (default): insert anyway and surface `similar_existing`.
   - `skip`: return the existing fact with `deduplicated: true`.
   - `supersede`: automatically supersede the top matching fact.
4. **Soft TTL expiration (`ttl_hours` → `expires_at`)**: Both `SearchCascade` and `ListFacts` filter `(expires_at IS NULL OR expires_at > now())` using a partial index on `expires_at`.

## Rationale & Trade-offs

- **Pros**:
  - Preserves auditability across agent sessions while keeping search results clean and up to date.
  - Scoping deduplication strictly to the exact target scope prevents a `team` fact from accidentally deduplicating against or superseding a `company` fact.
- **Cons / Trade-offs**:
  - Expired, superseded, and archived rows remain in `facts` until an external retention job prunes them (intentional for auditability, minimal storage impact with partial indexes on `status = 'active'`).
  - Similarity thresholds (`0.90` / `0.92`) are fixed constants in `internal/service/service.go`; future work may expose them in `ServerConfig` if different embedding models need tuning.

## Alternatives Considered

- **In-place `UPDATE` on `content` when superseding**: Rejected because overwriting content and embeddings destroys history and breaks reproducibility of prior sessions.
- **Hard `DELETE` on `archive_fact`**: Rejected for loss of provenance and broken references if sessions cite fact IDs.

## References

- [`internal/domain/fact.go`](../../internal/domain/fact.go) (`FactStatus`, `DedupMode`)
- [`internal/service/service.go`](../../internal/service/service.go) (`StoreFact`, `ArchiveFact`)
- [`internal/store/postgres/postgres.go`](../../internal/store/postgres/postgres.go) (`InsertFact`, `FindSimilarInScope`)
- [`internal/service/service_test.go`](../../internal/service/service_test.go) (`TestDedupSupersedeArchiveAndTTL`)
