# ADR-0024: Embeddings Stored in the Row

- **Status**: Accepted (amends [ADR-0003](0003-pgvector-unconstrained-column-and-partial-hnsw-index.md))
- **Date**: 2026-12-26

## Context

A 768-dimension embedding takes 3 kB. PostgreSQL moves large values out of any row over 2 kB, so every embedding sat in a separate table, and an exact search looked each one up through an index. Exact searches are the duplicate check on every store, at any scope size, and every search of a scope with up to 2,500 facts ([ADR-0011](0011-exact-dedup-and-guarded-hnsw-cascade-search.md), [ADR-0022](0022-planner-cost-for-the-hnsw-index.md)).

[ADR-0022](0022-planner-cost-for-the-hnsw-index.md) noted that keeping embeddings in the row halved the time, but left it alone because existing tables would have to be rewritten.

## Decision

Migration `006_inline_embeddings.sql` sets `toast_tuple_target` to 8160 on `facts`, so PostgreSQL moves values out only when the row doesn't fit in a page.

The migration doesn't rewrite existing rows. New facts get the faster layout, and both layouts work side by side. Whoever wants it for existing facts can run `VACUUM FULL facts`, which [Run punkd](../run-punkd.md#upgrade) describes.

## Measurements

4 vCPUs, `pgvector/pgvector:pg17` with its default settings, 63,800 made-up 768-dimension facts, with the changes of ADR-0022. "In the row" is after a `VACUUM FULL`, compared with a copy that had the same `VACUUM FULL` without the setting. Times are the range of medians over three runs of 40 searches, in milliseconds. Checks per second are with 8 callers, the lower of two runs.

| Facts in the team | Duplicate check, before | In the row | Checks per second, before | In the row |
| --- | --- | --- | --- | --- |
| 300 | 2.9–3.3 | 1.9–2.1 | 905 | 1,693 |
| 1,000 | 9.5–11.6 | 3.8–4.9 | 180 | 925 |
| 2,500 | 15.9–17.5 | 6.8–8.0 | 137 | 746 |
| 10,000 | 48.3–61.9 | 21.7–27.0 | 35 | 155 |
| 50,000 | 257–278 | 126–142 | | |

A search of a 2,500-fact team went from 22–24 to 9–12 ms. The total size on disk fell from 538 to 501 MB.

Some things got slower:

| | Before | In the row |
| --- | --- | --- |
| Search of the 50,000-fact team, through the HNSW index | 4.4–4.8 | 6.5–7.8 |
| Marking a fact verified | 1.1–5.5 | 2.6–3.3 |
| Listing a 10,000-fact team | 18–24 | 26–31 |

Storing a fact took 3 to 4 ms either way. With 1,536 dimensions the gain was about the same (10,000 facts: 73 to 27 ms). With 3,072 there was none, because the embedding alone is larger than a page.

`VACUUM FULL` took 35 to 41 seconds, most of it rebuilding the HNSW index. Raising `maintenance_work_mem` to 512 MB or more made it fail in a Docker container with the default 64 MB of shared memory, so the docs don't suggest it.

## Rationale & Trade-offs

- **Pros**:
  - The gain starts at a few hundred facts, not only in very large scopes.
  - Upgrading takes no longer than before, needs no extra disk, and needs no action.
- **Cons / Trade-offs**:
  - An upgraded server speeds up only as new facts replace old ones, unless someone runs `VACUUM FULL`.
  - Rows are larger, so anything that reads facts without their embeddings reads more pages. An update rarely fits on the row's own page, so it has to add to every index, HNSW included.
  - The duplicate check still grows with the scope.

## Alternatives Considered

- **`ALTER COLUMN embedding SET STORAGE MAIN`**: As fast, but PostgreSQL then moved the fact's text out of the row instead (24 MB of it).
- **Rewrite the table in the migration**: Everyone would get the gain at once, but `punkd` would block all reads and writes while it starts, for about 40 seconds at this size and longer on larger tables, and would need free disk space for a second copy of the table and its indexes.
- **Duplicate checks through the HNSW index**: Fast at any size, but it can miss a duplicate, which ADR-0011 rules out.

## References

- [`migrations/006_inline_embeddings.sql`](../../migrations/006_inline_embeddings.sql)
- [`internal/store/postgres/postgres_integration_test.go`](../../internal/store/postgres/postgres_integration_test.go) (`TestEmbeddingsAreStoredInTheRow`)
