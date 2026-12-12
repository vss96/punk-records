# ADR-0009: Layered Testing with Property-Based Tests

- **Status**: Accepted
- **Date**: 2026-12-12

## Context

Tests were mostly hand-picked examples: service tests over the memory store, an in-process HTTP round trip, MCP tools over in-memory transports, and one Postgres integration test. The memory and Postgres stores were tested separately, with different cases, so nothing showed that they behaved the same. They didn't: default limits differed, tie-break order differed, and the memory store accepted facts the database would reject. Nothing ran the real binaries together.

## Decision

1. **Five layers**, each owning what only it can see: domain values, the store contract, the service, the transports, and end-to-end over the real binaries. [docs/testing.md](../testing.md) describes each.
2. **Property-based tests with [rapid](https://pkg.go.dev/pgregory.net/rapid)** (`pgregory.net/rapid`) wherever a rule can be stated for all inputs. rapid has no dependencies, supports state-machine tests through `T.Repeat`, and shrinks failures automatically.
3. **One store contract.** `internal/store/storetest.Run` is the specification of `store.Store`. The memory and Postgres adapters both run it. Its core is a model-based test: random operation sequences (insert, supersede, archive, get, list, similar, search) checked against a brute-force reference model. Similarity checks allow a small tolerance for float32 rounding, and facts tied at a scope's cut-off may substitute for each other.
4. **The HNSW regression test moves into the contract.** `TestPostgresHNSWCrowdingAndGenericPlan` from [ADR-0007](0007-pgvector-hnsw-iterative-scan-and-literal-dim-predicate.md) becomes the contract case `BroadScopesDoNotCrowdOutNarrowOnes`, so every adapter must meet it. A PostgreSQL-only test, `TestSearchesCanUseHNSWIndexUnderGenericPlans`, covers the other half of ADR-0007: it runs `EXPLAIN (GENERIC_PLAN)` on the store's own search SQL and requires every per-scope branch to use the partial HNSW index.
5. **End-to-end tests** live in `e2e/` behind the `e2e` build tag. They build `punkd` and `punk-mcp`, drive a stdio agent and a Streamable HTTP agent against one daemon, and stop it with `SIGTERM`. They run against the memory store by default and also against PostgreSQL when `TEST_DATABASE_URL` is set.
6. **Each property is checked against a planted bug** before it is trusted, so a property that can never fail isn't mistaken for coverage.

## Rationale & Trade-offs

- **Pros**:
  - The contract found real drift between the stores (defaults, ordering, validation), which is now fixed.
  - Turning off `hnsw.iterative_scan` fails both the crowding example and the model-based test, so the ADR-0007 fix is guarded twice.
  - Generated inputs reach cases nobody would write by hand, such as `NaN` confidence and TTL overflow.
- **Cons / Trade-offs**:
  - Property failures need the seed or fail file to reproduce.
  - The Postgres model-based test leaves one company per run in the test database.
  - End-to-end tests need a free local port and build the binaries, so they sit behind a build tag rather than in `go test ./...`.

## Alternatives Considered

- **`testing/quick`**: in the standard library, but it doesn't shrink failures or support state machines.
- **gopter**: similar capabilities, but a heavier API and less active.
- **Separate example tests per store**: what existed; it let the stores drift apart.

## References

- [docs/testing.md](../testing.md)
- [`internal/store/storetest/`](../../internal/store/storetest/)
- [`e2e/e2e_test.go`](../../e2e/e2e_test.go)
