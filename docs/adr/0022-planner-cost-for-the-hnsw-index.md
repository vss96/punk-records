# ADR-0022: Planner Cost for the HNSW Index

- **Status**: Accepted (amends [ADR-0011](0011-exact-dedup-and-guarded-hnsw-cascade-search.md))
- **Date**: 2026-12-25

## Context

ADR-0011 sent a scope with more than 1,000 facts to the HNSW index. Its query only allows the index, though; the planner still chooses, and at PostgreSQL's default `random_page_cost` of 4 it chose to read and sort every fact of a 10,000-fact team. That default assumes random reads are far slower than sequential ones, as on a spinning disk. It also can't see that embeddings are stored out of line, so it underestimates what the sort reads.

Measured on 4 vCPUs with the `pgvector/pgvector:pg17` image and its default settings. The table held 63,800 made-up 768-dimension facts in five companies, and each search covered one team and its company. Times are medians in milliseconds, and searches per second are with 8 callers. Recall is how many of the exact top 10 the search returned, over 60 searches.

| Facts in the team | Cost 4: time | Per second | Recall | Cost 1.1: time | Per second | Recall |
| --- | --- | --- | --- | --- | --- | --- |
| 300 | 4.2 | 681 | 146/146 | 4.9 | 631 | 146/146 |
| 1,000 | 6.8 | 269 | 292/292 | 7.7 | 256 | 292/292 |
| 2,500 | 17.6 | 63 | 578/578 | 21.1 | 60 | 578/578 |
| 10,000 | 60.7 | 16 | 600/600 | 7.3 | 520 | 599/600 |
| 50,000 | 10.4 | 202 | 590/600 | 7.3 | 633 | 590/600 |

The runs were made one after the other, so differences of a millisecond or two are noise. A cost of 2 gave results close to 1.1.

## Decision

Each pooled connection sets `random_page_cost` to 1.1, the usual value for SSDs, if it is still 4. A server, role, database, or `DATABASE_URL` that sets another value keeps it.

The default of `PUNK_EXACT_SEARCH_MAX_FACTS` rises from 1,000 to 2,500 facts, so scopes up to that size are always searched exactly.

The second change came from a review of the first. With 59,100 made-up facts, pgvector 0.8.1, and the old limit, the lower cost moved a 1,500-fact team from an exact search to the index. That was faster (8.5 to 3.2 ms) but found only 375 of the 400 facts in the exact top tens. When another company's facts were closer to the query, it found all 400 but took 52.5 ms instead of 8.8, because the index had to read past the other company's facts. An exact search of a scope that size is both quick and right.

## Rationale & Trade-offs

- **Pros**: Searches of large scopes use the index that ADR-0011 built for them, with no setup.
- **Cons / Trade-offs**:
  - Someone who chose 4 on purpose can't be told apart from the default, and gets 1.1.
  - Above 2,500 facts, a search can now miss a fact that sorting every row would have found, and can slow down when other scopes' facts crowd the query, as in the review's test. Raising `PUNK_EXACT_SEARCH_MAX_FACTS` avoids both, at the cost of time.
  - The vectors were random clusters, not real embeddings, so recall on real facts may differ.

## Alternatives Considered

- **Document the setting**: Leaves the default slow, and most people would not find it.
- **`enable_sort = off`**: Forces the index even where the exact path is cheaper.
- **Store embeddings in the row (`SET STORAGE MAIN`)**: Halved the time to scan 10,000 facts exactly (34 to 15 ms), which would help duplicate checks too. Existing tables would have to be rewritten, so it is left for its own decision.

## References

- [`internal/store/postgres/postgres.go`](../../internal/store/postgres/postgres.go) (`New`)
- [`internal/store/postgres/postgres_integration_test.go`](../../internal/store/postgres/postgres_integration_test.go) (`TestRandomPageCost`)
