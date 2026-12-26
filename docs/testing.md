# Testing

Punk Records is tested in five layers. Each layer checks what only it can see and trusts the layers below it. Most tests are property-based, written with [rapid](https://pkg.go.dev/pgregory.net/rapid): rapid generates hundreds of inputs per run and, when one fails, shrinks it to the smallest input that still fails.

| Layer | Where | What it proves | Needs |
| --- | --- | --- | --- |
| Domain | `internal/domain/*_test.go` | Typed values hold their invariants: a `Scope` always has exactly one valid column set, an `Embedding` is always finite and non-zero, `Fact` JSON round-trips byte for byte, and `CallerContext.Merge` is associative and idempotent. | nothing |
| Store contract | `internal/store/storetest` | Every `store.Store` behaves the same way: examples for the org rules, supersede, archive, tie-breaks, and HNSW crowding, plus a **model-based test** that runs random operation sequences against the store and a brute-force reference model. | nothing for memory; PostgreSQL for the postgres adapter |
| Service | `internal/service/*_test.go` | Search results are always well formed (within the limit, ranked, above the floor, carrying the requested tags, and never from a sibling team); a fact is always found by its own words; dedup modes behave; every malformed request is rejected and stores nothing. | nothing |
| Transport | `internal/api`, `internal/mcpserver` | Calling the service over HTTP gives the same answer as calling it directly, for random valid and invalid requests; domain errors survive the wire; the MCP tools work over in-memory transports. | nothing |
| End-to-end | `e2e/` (build tag `e2e`) | The real `punkd` and `punk-mcp` binaries work together: REST seeding, a stdio agent and a Streamable HTTP agent sharing facts, team isolation, supersede, archive, API-key enforcement, and clean shutdown on `SIGTERM`. | a free local port; PostgreSQL optional |

## Running the tests

```bash
make test
```

That runs everything that needs no database: domain, memory-store contract, service, and transport tests, with the race detector.

```bash
make up
```

```bash
make test-integration
```

`make up` starts PostgreSQL + pgvector in Docker. `make test-integration` then runs the same store contract against it, including the model-based test and the HNSW crowding checks from [ADR-0007](adr/0007-pgvector-hnsw-iterative-scan-and-literal-dim-predicate.md). It also checks, with `EXPLAIN (GENERIC_PLAN)`, that every search branch can use the partial HNSW index when PostgreSQL plans the query generically. Point it at another database with `TEST_DATABASE_URL`.

```bash
make test-e2e
```

This builds both binaries and runs the end-to-end scenario against the in-memory store. With `TEST_DATABASE_URL` set it also runs the scenario against PostgreSQL.

```bash
make test-all
```

`make test-all` runs vet and every layer, with PostgreSQL.

```bash
make docker-build docker-smoke
```

This builds the `punkd` image from the `Dockerfile` and runs [`scripts/docker-smoke-test.sh`](../scripts/docker-smoke-test.sh) against it: on the memory store, it seeds an org, stores and searches a fact over REST, and checks that the container runs as the non-root `punk` user and that its `HEALTHCHECK` reports healthy. CI runs it on every pull request, and the release workflow runs it before it pushes an image. Set `IMAGE` to test another tag.

```bash
make helm-lint
make docker-build helm-smoke
```

`make helm-lint` lints and renders the Helm chart with each set of values in [`charts/punk-records/ci`](../charts/punk-records/ci), and checks that it refuses values `punkd` could not run with. `make helm-smoke` runs [`scripts/helm-smoke-test.sh`](../scripts/helm-smoke-test.sh), which needs `kind`, `kubectl`, `helm`, and Docker: it installs the chart and the image in a throwaway cluster, stores a fact, restarts PostgreSQL, changes the API key with an upgrade, and checks that the fact is still there. CI runs both.

### Running with Please (`pleasew`)

```bash
./pleasew test //...               # unit, property, and hermetic e2e tests
./pleasew test //... --exclude=e2e # skip e2e binary tests
./pleasew puku lint                # verify BUILD files match Go sources
./pleasew puku sync -w             # sync go.mod dependency versions into third_party/go/BUILD
```

PostgreSQL integration tests skip automatically unless `buildconfig.test-database-url` is provided:

```bash
./pleasew test //internal/store/postgres/... //e2e/... \
  -o 'buildconfig.test-database-url:postgres://punkrecords:punkrecords@localhost:5432/punkrecords?sslmode=disable'
```

## Scoring search quality

The layers above check that search follows its rules. `make eval` measures whether the rules find the right fact, on a fixed set of facts and queries ([ADR-0018](adr/0018-retrieval-test-set.md)). It takes the embedding model from the same variables as `punkd`, and needs no database. With Ollama, start it and pull each model first:

```bash
ollama pull embeddinggemma && ollama pull nomic-embed-text
EMBEDDING_PROVIDER=ollama make eval                                    # embeddinggemma
EMBEDDING_PROVIDER=ollama EMBEDDING_MODEL=nomic-embed-text make eval
EMBEDDING_PROVIDER=ollama make eval EVAL_FLAGS=-misses                 # list what went wrong
```

Run it before and after a change to ranking, a threshold, or the text that gets embedded, with more than one model. Compare the groups of queries, not only the total: the set is small, so one query is 1.3 points of the total and 10 points of the smaller groups. `localhash` runs too, but only matches words, so its scores are not meaningful.

The set is in [`internal/eval/data/`](../internal/eval/data/). To add a case, append a line to `queries.jsonl` whose `want` is the `key` of a fact in `facts.jsonl`. `make test` checks that the fact exists and that the caller can see it.

## Working with rapid

Each property runs 100 generated cases by default. Useful flags (pass them after the package, e.g. `go test ./internal/service/ -run TestDedupModes -rapid.checks=2000`):

| Flag | Use |
| --- | --- |
| `-rapid.checks=N` | Run N cases instead of 100. Raise it when hunting a rare bug. |
| `-rapid.steps=N` | Average number of operations per model-based run (default 30). |
| `-rapid.seed=S` | Replay a run exactly. A failure prints its seed. |
| `-rapid.failfile=PATH` | Replay a failure from the file rapid wrote. |
| `-rapid.v` | Print every generated value. |

When a property fails, rapid prints the shrunk input (each `Draw` with its label) and a line to reproduce it. It also writes a fail file under `testdata/rapid/` next to the test; those files are ignored by git.

The PostgreSQL model-based test creates a new company per run and never deletes it. Throwaway test databases are fine; don't point `TEST_DATABASE_URL` at a database you care about.

The store contract runs with the default exact-search threshold, so its small scopes are searched exactly and the model-based test is deterministic. The HNSW path is tested separately in `internal/store/postgres` ([ADR-0011](adr/0011-exact-dedup-and-guarded-hnsw-cascade-search.md)): crowding with the team answered by the exact fallback and by HNSW itself, a forced short HNSW result that must fall back to exact, a duplicate-island regression test, and a recall test on random vectors that must reach recall@5 of 0.9. They check which path ran with `EXPLAIN ANALYZE` on the store's own query. Those tests use their own vector dimensions where they fill an HNSW index with unusual data, and keep their noise facts in fixed companies (`storetest-islands`, `storetest-short-noise`) that later runs reuse.

## Adding a store adapter

A new `store.Store` implementation is correct when it passes the contract:

```go
func TestStoreContract(t *testing.T) {
	st := mystore.New( /* configured for storetest.Dim-dimension embeddings */ )
	storetest.Run(t, st)
}
```

The suite uses 4-dimensional embeddings (`storetest.Dim`). Each subtest creates its own company, so the suite can share a database with other data.

## Writing a new property

- **Test the interface, not the implementation.** Properties go through the same calls production code makes: `Service` methods, `store.Store`, `api.Client`.
- **Prefer a reference model to a hand-picked expected value.** The store's model is a list of facts plus brute-force search. It is short enough to be obviously correct, so any difference from it is a store bug.
- **Generate from the domain's vocabulary.** Draw slugs, scope types, and tags from the small sets the org defines, so cases collide often: two facts in one scope, a fact with the requested tag. Random strings almost never collide.
- **Check that the property can fail.** Break the code on purpose (drop a filter, ignore a weight) and watch the property catch it before trusting it. Every property in this repo was checked this way.
