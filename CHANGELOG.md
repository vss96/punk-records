# Changelog

Each release has a section here, headed by its tag. [The release workflow](https://github.com/vss96/punk-records/blob/main/.github/workflows/release-binaries.yml) copies that section into the GitHub Release, so links must be absolute.

## v0.1.0

The first tagged release of Punk Records, a shared, searchable memory for agent sessions, scoped to your company, units, teams, and functions.

### What's in it

- **`punkd`**, the server: REST and MCP over HTTP, on PostgreSQL with `pgvector`, or in memory for a trial.
- **`punk-mcp`**, a stdio MCP server that forwards to `punkd`, and **`punk`**, a CLI for org setup, search, import and export, and diagnostics.
- **Search** across team, unit, function, and company, ranked by similarity and scope.
- **Fact history**: duplicate detection, superseding, expiry, sources, and verification. Facts that contain secrets are rejected.
- **Embeddings** from OpenAI, Gemini, or a local Ollama, with `embeddinggemma` as its default model.

### Install

- **Binaries** for Linux, macOS, and Windows are attached to the [GitHub Release](https://github.com/vss96/punk-records/releases/tag/v0.1.0), with `checksums.txt`.
- **Image**: `ghcr.io/vss96/punk-records:0.1.0`, for `linux/amd64` and `linux/arm64`. The image tag has no `v`.
- **Go**: `go install github.com/vss96/punk-records/cmd/punk@v0.1.0`, and the same for `punk-mcp` and `punkd`.

The [documentation](https://vss96.github.io/punk-records/) covers setup.

### Upgrading from an earlier build

This applies if you already run Punk Records from a source checkout.

1. **Back up the database.** `punkd` applies pending migrations when it starts, and there are no down migrations. Migration `002` adds an index, and `003` adds five columns to `facts` for sources and verification. Existing facts are kept, and start with no sources and unverified. Migrations and the vector index have 20 seconds in total, after which `punkd` exits with an error.
2. **If you use Ollama without naming a model, set `EMBEDDING_MODEL=nomic-embed-text`** (`OLLAMA_EMBED_MODEL` with Docker Compose) before you start the new `punkd`. The default is now `embeddinggemma`, and facts stored with the old default don't appear in its searches or duplicate checks. See [ADR-0019](https://github.com/vss96/punk-records/blob/v0.1.0/docs/adr/0019-embeddinggemma-as-default-ollama-model.md).
3. **If you use Ollama, decide on `OLLAMA_TASK_PROMPTS` too.** Models such as `nomic-embed-text` now get the prompts they were trained with, and their facts are stored under a new model name, such as `nomic-embed-text+prompts-v1`. Facts stored without prompts no longer appear in searches or duplicate checks, though they are still listed. Set `OLLAMA_TASK_PROMPTS=false` to keep using them. `all-minilm`, `bge-m3`, and other models without prompts are not affected. See [ADR-0013](https://github.com/vss96/punk-records/blob/v0.1.0/docs/adr/0013-ollama-task-prompts-and-prompted-model-labels.md).
4. **Upgrade `punkd` before `punk-mcp` and `punk`.** An older `punkd` rejects a fact with `sources` (`400`) and doesn't have the verify endpoint (`404`).
5. **Check that clients can still reach `punkd`.** Without `PUNK_API_KEY`, it now listens on `127.0.0.1` unless `PUNK_ADDR` says otherwise. Docker Compose publishes its ports on `127.0.0.1` too; to open `punkd` to other machines, set `PUNK_API_KEY` and `PUNK_BIND=0.0.0.0`.
