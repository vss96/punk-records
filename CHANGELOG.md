# Changelog

Each release has a section here, headed by its tag. [The release workflow](https://github.com/vss96/punk-records/blob/main/.github/workflows/release-binaries.yml) copies that section into the GitHub Release, so links must be absolute.

## v0.4.0

### Added

- **`punk reembed`** makes facts searchable again after you change the embedding model. They keep their IDs, history, and verifications. [ADR-0023](https://github.com/vss96/punk-records/blob/main/docs/adr/0023-batches-and-reembedding.md) has the details.
- **A Helm chart** to run `punkd` on Kubernetes, with your own PostgreSQL or one it starts for you: `oci://ghcr.io/vss96/charts/punk-records`. See [Run punkd on Kubernetes](https://vss96.github.io/punk-records/kubernetes).
- **`punk get <fact-id>`** shows one fact, with its status, sources, and replacement.
- **`punk doctor` checks search**, so it now fails when the embedding provider is down. Before, every line said `[OK]` while nothing could be stored or found.

### Changed

- **Faster imports with hosted embedding providers.** In a test with a simulated provider that takes 150 ms per request, importing 320 facts took 9 seconds instead of 64. With Ollama on a CPU, expect little change. The new `punk import` needs a `punkd` of this release, so upgrade `punkd` first.
- **Faster searches of large scopes.** In a test with 10,000 facts in one team, a search took 7 ms in PostgreSQL instead of 61 ms. Teams with up to 2,500 facts get exact results. `punkd` now sets PostgreSQL's `random_page_cost` to 1.1 on its own connections, unless you set it yourself. [ADR-0022](https://github.com/vss96/punk-records/blob/main/docs/adr/0022-planner-cost-for-the-hnsw-index.md) has the measurements.
- **Faster duplicate checks.** Storing a fact looks for near-duplicates in its scope first. That now takes about half the time, as do searches of teams with up to 2,500 facts, and a server with several callers at once can do four to five times as many in teams of 1,000 to 10,000. It applies to facts stored from now on. To convert older ones, see [Speed up older facts](https://vss96.github.io/punk-records/run-punkd#speed-up-older-facts). [ADR-0024](https://github.com/vss96/punk-records/blob/main/docs/adr/0024-embeddings-in-the-row.md) has the measurements.
- **Docker Compose runs the released image** instead of compiling `punkd`. To run your checkout, add `--build`. To upgrade, run `docker compose pull` first.
- **A failing embedding provider is `503`**, with a message that says so, instead of `500 internal server error`. The details stay in `punkd`'s log, for MCP over HTTP too. Those tool errors used to show the provider's address.
- **Imports wait out a provider's rate limit**, trying each embedding request up to three more times.

## v0.3.0

### Added

- **Keys for each team.** `punk keys create checkout-agents --team checkout` makes a key that can read all of the company's facts and change only that team's. A maintainer key can also change unit, function, and company facts, which reach every team they apply to, and an admin key can do everything. Facts record the name of the key they were written with. See [Give each team a key](https://vss96.github.io/punk-records/run-punkd#give-each-team-a-key) and [ADR-0021](https://github.com/vss96/punk-records/blob/v0.3.0/docs/adr/0021-team-keys-and-fact-review.md).
- **Review for wider facts.** A unit, function, or company fact stored with a member key is only proposed: searches leave it out until someone with a maintainer key approves it with `punk review`. See [Review wider facts](https://vss96.github.io/punk-records/run-punkd#review-wider-facts).
- Facts that contain a Punk Records key are rejected, like those with other credentials.

### Changed

- Over HTTP, an MCP session only accepts the key that opened it.

### Upgrading from v0.2.x

Nothing changes until you create a key: `PUNK_API_KEY` still opens everything, and a `punkd` without it still runs without authentication. After you create one, `punkd` needs `PUNK_API_KEY` to start. It must be a key of its own, not one from `punk keys create`. Existing facts stay active.

## v0.2.1

### Changed

- **Agents are asked to search before any change, even of a single value**, and to search again in other words if nothing fits. The instructions `punkd` and `punk-mcp` send used to ask only before a "non-trivial task". In a small test, agents then missed a recorded rule in 3 of 12 small requests that broke one, and in none with the new wording. If you copied the [suggested instructions](https://vss96.github.io/punk-records/guide#suggested-agent-instructions) into your `CLAUDE.md` or `AGENTS.md`, copy them again. [ADR-0020](https://github.com/vss96/punk-records/blob/v0.2.1/docs/adr/0020-search-before-every-change.md) has the details.

## v0.2.0

### Changed

- **Ollama's default model is now `embeddinggemma`** instead of `nomic-embed-text`. On the project's own test set, the right fact comes first for 86% of queries instead of 68%, at the same speed on CPU and with the same vector size. If you use Ollama without naming a model, read the upgrade step below. [ADR-0019](https://github.com/vss96/punk-records/blob/v0.2.0/docs/adr/0019-embeddinggemma-as-default-ollama-model.md) has the comparison.
  - It is a 621 MB download instead of 274 MB, and needs Ollama 0.11.10 or newer.
  - It is under the [Gemma Terms of Use](https://ai.google.dev/gemma/terms), not an open source license.
  - It recognizes fewer reworded duplicates at the current threshold: 21% of test pairs, against 57%.

### Added

- **`make eval`**, for contributors, scores search quality with any supported embedding model on a fixed set of facts and queries. See [Scoring search quality](https://github.com/vss96/punk-records/blob/v0.2.0/docs/testing.md#scoring-search-quality).

### Upgrading from v0.1.0

**If you use Ollama without naming a model, set `EMBEDDING_MODEL=nomic-embed-text`** (`OLLAMA_EMBED_MODEL` with Docker Compose) before you start the new `punkd`. Otherwise it uses `embeddinggemma`, and the facts you already stored don't appear in searches or duplicate checks. They are not deleted: naming the old model brings them back. OpenAI, Gemini, and Ollama setups that name a model need no change.

## v0.1.0

The first tagged release of Punk Records, a shared, searchable memory for agent sessions, scoped to your company, units, teams, and functions.

### What's in it

- **`punkd`**, the server: REST and MCP over HTTP, on PostgreSQL with `pgvector`, or in memory for a trial.
- **`punk-mcp`**, a stdio MCP server that forwards to `punkd`, and **`punk`**, a CLI for org setup, search, import and export, and diagnostics.
- **Search** across team, unit, function, and company, ranked by similarity and scope.
- **Fact history**: duplicate detection, superseding, expiry, sources, and verification. Facts that contain secrets are rejected.
- **Embeddings** from OpenAI, Gemini, or a local Ollama.

### Install

- **Binaries** for Linux, macOS, and Windows are attached to the [GitHub Release](https://github.com/vss96/punk-records/releases/tag/v0.1.0), with `checksums.txt`.
- **Image**: `ghcr.io/vss96/punk-records:0.1.0`, for `linux/amd64` and `linux/arm64`. The image tag has no `v`.
- **Go**: `go install github.com/vss96/punk-records/cmd/punk@v0.1.0`, and the same for `punk-mcp` and `punkd`.

The [documentation](https://vss96.github.io/punk-records/) covers setup.

### Upgrading from an earlier build

This applies if you already run Punk Records from a source checkout.

1. **Back up the database.** `punkd` applies pending migrations when it starts, and there are no down migrations. Migration `002` adds an index, and `003` adds five columns to `facts` for sources and verification. Existing facts are kept, and start with no sources and unverified. Migrations and the vector index have 20 seconds in total, after which `punkd` exits with an error.
2. **If you use Ollama, decide on `OLLAMA_TASK_PROMPTS` before you start the new `punkd`.** Models such as `nomic-embed-text` (the default) now get the prompts they were trained with, and their facts are stored under a new model name, such as `nomic-embed-text+prompts-v1`. Facts stored without prompts no longer appear in searches or duplicate checks, though they are still listed. Set `OLLAMA_TASK_PROMPTS=false` to keep using them. `all-minilm`, `bge-m3`, and other models without prompts are not affected. See [ADR-0013](https://github.com/vss96/punk-records/blob/v0.1.0/docs/adr/0013-ollama-task-prompts-and-prompted-model-labels.md).
3. **Upgrade `punkd` before `punk-mcp` and `punk`.** An older `punkd` rejects a fact with `sources` (`400`) and doesn't have the verify endpoint (`404`).
4. **Check that clients can still reach `punkd`.** Without `PUNK_API_KEY`, it now listens on `127.0.0.1` unless `PUNK_ADDR` says otherwise. Docker Compose publishes its ports on `127.0.0.1` too; to open `punkd` to other machines, set `PUNK_API_KEY` and `PUNK_BIND=0.0.0.0`.
