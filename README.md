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
```

See [Testing](docs/testing.md) for the test layers and how to work with the property tests.

## Documentation & ADRs

- [Using Punk Records](docs/guide.md): running `punkd`, modelling your org, connecting agents, and using the tools well
- [Testing](docs/testing.md)
- [Domain Context & Invariants](CONTEXT.md)
- [Architecture Overview](docs/architecture.md)
- [HTTP & MCP API Reference](docs/api.md)
- [Architecture Decision Records (ADRs)](docs/adr/README.md)
