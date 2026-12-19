# Punk Records

![Punk Records](docs/punk-records.png)

A shared, embedding-backed knowledge store in Go + PostgreSQL (`pgvector`) — named after Vegapunk's shared cloud brain — so agent sessions can sync discoveries and make them searchable across your organization's matrix hierarchy.

## Matrix Hierarchy & Search Cascade

```
company (e.g. "acme")                         [weight: 0.78]
 ├── unit (e.g. "payments")                   [weight: 0.90]
 │    └── team (e.g. "checkout")              [weight: 1.00]
 └── function (cross-cutting, "engineering")  [weight: 0.85]
```

- **Tree + Cross-Cutting Axis**: Every `team` belongs to one `unit` under a `company`. Passing a `team` automatically resolves its parent `unit`. `function` (`engineering`, `product`, `ops`, etc.) cuts across units inside the same `company`.
- **Weighted Upward Cascade (default)**: Searching checks every scope along the caller's path (`team`, `unit`, `function`, `company`), runs a per-scope top-K vector search so large company corpora never crowd out team facts, and ranks by `cosine_similarity * scope_weight`.
- **Team-Only Mode**: Set `team_only: true` on search requests (or `POST /api/v1/facts/search`) to restrict strictly to the caller's team.

## Components

- **`cmd/punkd`**: Shared HTTP REST API + Streamable HTTP MCP server (`/mcp`). Uses PostgreSQL + `pgvector` (auto-runs `migrations/001_init.sql` and creates an HNSW index for dimensions `<= 2000`), or falls back to an in-memory store when `DATABASE_URL` is unset.
- **`cmd/punk-mcp`**: Lightweight stdio MCP server for local agent clients (Claude Code, Cursor, Antigravity) that forwards tool calls to `punkd` with session org defaults.

## Quickstart

1. **Start PostgreSQL with `pgvector`**:
   ```bash
   docker compose up -d postgres
   ```

2. **Start `punkd`** (using `localhash` for quick local testing, or configure `openai` / `gemini` / `ollama`):
   ```bash
   export DATABASE_URL="postgres://punkrecords:punkrecords@localhost:5432/punkrecords?sslmode=disable"
   export EMBEDDING_PROVIDER=localhash
   go run ./cmd/punkd
   ```

3. **Seed your org hierarchy**:
   ```bash
   curl -sX POST http://localhost:8080/api/v1/companies \
     -H 'Content-Type: application/json' \
     -d '{"slug":"acme","name":"Acme Corp"}'

   curl -sX POST http://localhost:8080/api/v1/companies/acme/units \
     -H 'Content-Type: application/json' \
     -d '{"slug":"payments","name":"Payments Unit"}'

   curl -sX POST http://localhost:8080/api/v1/companies/acme/teams \
     -H 'Content-Type: application/json' \
     -d '{"unit_slug":"payments","slug":"checkout","name":"Checkout Team"}'

   curl -sX POST http://localhost:8080/api/v1/companies/acme/functions \
     -H 'Content-Type: application/json' \
     -d '{"slug":"engineering","name":"Engineering"}'
   ```

4. **Store & search facts via HTTP**:
   ```bash
   curl -sX POST http://localhost:8080/api/v1/facts \
     -H 'Content-Type: application/json' \
     -d '{
       "context": {"company":"acme","team":"checkout","function":"engineering","session_id":"session-1","user":"alice"},
       "scope_type": "team",
       "content": "Checkout service requires pgxpool max 20 connections per pod",
       "tags": ["postgres", "checkout"]
     }'

   curl -sX POST http://localhost:8080/api/v1/facts/search \
     -H 'Content-Type: application/json' \
     -d '{
       "context": {"company":"acme","team":"checkout","function":"engineering"},
       "query": "postgres connection pool limit"
     }'
   ```

## Embedding Providers

| Provider | `EMBEDDING_PROVIDER` | Required Env Vars | Default Model & Dim |
| --- | --- | --- | --- |
| Local Hash (dev/test only) | `localhash` | none | `localhash-v1-256` (256) |
| OpenAI | `openai` | `OPENAI_API_KEY` | `text-embedding-3-small` (1536) |
| Google Gemini | `gemini` | `GEMINI_API_KEY` | `gemini-embedding-001` (768) |
| Ollama (local) | `ollama` | `OLLAMA_URL` (default `http://localhost:11434`) | `nomic-embed-text` (768) |

Override defaults with `EMBEDDING_MODEL` and `EMBEDDING_DIMENSIONS`. Note: facts are matched only against embeddings created with the same `embedding_model` and `embedding_dim`.

With Ollama, models trained with retrieval prompts (`nomic-embed-text`, `nomic-embed-text-v2-moe`, `embeddinggemma`, `qwen3-embedding`, `mxbai-embed-large`, `snowflake-arctic-embed`, `snowflake-arctic-embed2`) get their query and document prompts added, and their facts are stored under the model name plus `+prompts-v1` (for example `nomic-embed-text+prompts-v1`). **Upgrading from an earlier release with facts already stored under one of those models?** Set `OLLAMA_TASK_PROMPTS=false` to keep them searchable and deduplicated. See [ADR-0013](docs/adr/0013-ollama-task-prompts-and-prompted-model-labels.md).

### Local Embedding Performance (Ollama, CPU only)

Measured with Ollama 0.40.22 on a 4 vCPU Xeon @ 2.1 GHz with 15 GB RAM and no GPU. Each text was sent as its own `/api/embed` request, which is how `punkd` calls Ollama. Latencies are median / p95 in milliseconds.

| Model | Size | Dim | Cold load | Query (~5 tokens) | Fact (~60 tokens) | Long (~480 tokens) | Throughput |
| --- | --- | --- | --- | --- | --- | --- | --- |
| `all-minilm` | 45 MB | 384 | 0.27 s | 7 / 11 | 13 / 17 | 35 / 39 | ~75 texts/s |
| `snowflake-arctic-embed:s` | 67 MB | 384 | 0.27 s | 9 / 12 | 20 / 23 | 138 / 153 | ~42 texts/s |
| `nomic-embed-text` (default) | 274 MB | 768 | 0.54 s | 27 / 37 | 88 / 98 | 615 / 634 | ~10 texts/s |
| `embeddinggemma` | 621 MB | 768 | 1.07 s | 27 / 35 | 85 / 93 | 596 / 613 | ~10 texts/s |
| `qwen3-embedding:0.6b` | 639 MB | 1024 | 1.33 s | 28 / 38 | 103 / 112 | 836 / 881 | ~9 texts/s |
| `mxbai-embed-large` | 669 MB | 1024 | 0.85 s | 62 / 73 | 202 / 237 | 1356 / 1483 | ~4.7 texts/s |
| `bge-m3` | 1.2 GB | 1024 | 2.11 s | 62 / 78 | 239 / 263 | 1567 / 1661 | ~4.5 texts/s |

- **End to end with the default model:** `punkd` (in-memory store, `nomic-embed-text`) took 65–80 ms to store a fact and 30–43 ms to search.
- **Cold load:** the first request after Ollama unloads an idle model (5 minutes by default) adds the cold-load time. Set `OLLAMA_KEEP_ALIVE` on the Ollama server to keep the model loaded.
- **Bulk imports:** this is the slow case on CPU. 10,000 facts take about 17 minutes with `nomic-embed-text` and about 2 minutes with `all-minilm`.
- **Batching:** on CPU, sending 64 texts in one request was no faster than 4 concurrent single-text callers.
- **Other hardware:** machines with a GPU or Apple Silicon should be faster. These numbers were measured on CPU only.
- **Licenses:** Ollama models are free to pull and run locally, but each keeps its own license. `embeddinggemma` is under the Gemma Terms of Use; the others listed are Apache 2.0 or MIT.

## MCP Client Configuration

Build the binaries:
```bash
make build
```

### Stdio (`punk-mcp`)
```json
{
  "mcpServers": {
    "punk-records": {
      "command": "/path/to/punk-records/bin/punk-mcp",
      "env": {
        "PUNK_URL": "http://localhost:8080",
        "PUNK_COMPANY": "acme",
        "PUNK_TEAM": "checkout",
        "PUNK_FUNCTION": "engineering",
        "PUNK_USER": "alice"
      }
    }
  }
}
```

### Streamable HTTP (`/mcp` on `punkd`)
Point an HTTP-capable MCP client at `http://localhost:8080/mcp` and pass optional headers:
- `Authorization: Bearer <PUNK_API_KEY>` (when `PUNK_API_KEY` is set)
- `X-Punk-Company`, `X-Punk-Team`, `X-Punk-Unit`, `X-Punk-Function`, `X-Punk-User`, `X-Punk-Session-ID`, `X-Punk-Agent`

### Exposed MCP Tools
- `search_facts`: Weighted upward cascade across `team > unit > function > company` (or `team_only: true`).
- `store_fact`: Store a fact (defaults to `team` scope; supports `dedup_mode`: `allow`, `skip`, `supersede`, plus `ttl_hours` and `supersedes_fact_id`).
- `list_facts`: List active facts in a scope.
- `archive_fact`: Archive an outdated fact by UUID.
- `get_org_hierarchy`: Inspect available units, teams, functions, and session defaults.

## Development & Tests

```bash
make vet
make test              # domain, store contract (memory), service, transport; no database
make up                # PostgreSQL + pgvector in Docker
make test-integration  # store contract against PostgreSQL
make test-e2e          # real punkd + punk-mcp binaries
make docker-build docker-smoke  # build the image and smoke-test it
```

See [Testing](docs/testing.md) for the test layers and how to work with the property tests.

### Releases

Pushing a tag such as `v1.2.3` runs [the release workflow](.github/workflows/release.yml), which smoke-tests the image and publishes `ghcr.io/vss96/punk-records:1.2.3`, `:1.2` and `:latest` for `linux/amd64` and `linux/arm64`. Dependabot opens weekly PRs for Go modules, GitHub Actions, and the Dockerfile's base images.

## Documentation & ADRs

- [Using Punk Records](docs/guide.md): running `punkd`, modelling your org, connecting agents, and using the tools well
- [Testing](docs/testing.md)
- [Domain Context & Invariants](CONTEXT.md)
- [Architecture Overview](docs/architecture.md)
- [HTTP & MCP API Reference](docs/api.md)
- [Architecture Decision Records (ADRs)](docs/adr/README.md)
