# Run punkd

`punkd` is one daemon: the REST API, the Streamable HTTP MCP endpoint at `/mcp`, and the embedding calls.

## Try it locally

With zero setup (in-memory store, `localhash`, data lost on restart):

```bash
EMBEDDING_PROVIDER=localhash go run ./cmd/punkd
```

With real semantic search (PostgreSQL + `pgvector` + Ollama + `punkd`, no external API keys):

```bash
docker compose --profile ollama up -d
```

Compose publishes `punkd`, PostgreSQL, and Ollama on `127.0.0.1` only. To let other machines reach `punkd`, set `PUNK_API_KEY` and `PUNK_BIND=0.0.0.0`.

## Run it for a team

Use PostgreSQL + pgvector and a real [embedding provider](embeddings.md):

```bash
docker compose up -d postgres
```

Generate the API key first and keep it: `punk`, `punk-mcp`, and remote agents all need the same value.

```bash
export PUNK_API_KEY="$(openssl rand -hex 32)"
```

```bash
DATABASE_URL="postgres://punkrecords:punkrecords@localhost:5432/punkrecords?sslmode=disable" \
EMBEDDING_PROVIDER=openai OPENAI_API_KEY=sk-... \
go run ./cmd/punkd
```

Then [model your org](model-your-org.md) and [connect agents](connect-agents.md).

## Upgrade

Upgrade `punkd` before `punk` and `punk-mcp`. It rejects request fields it doesn't know, so a newer client can fail against an older `punkd`. Migrations run when it starts.

## Security

### Who can do what

There is one shared API key. Anyone holding it can act as any caller, in any company, because the caller context is taken from the request. Treat the key as access to all of the deployment's knowledge.

### Use TLS beyond localhost

`punkd` serves plain HTTP. Anywhere other than your own machine, put it behind a TLS-terminating reverse proxy and give clients the `https://` address, so the API key isn't sent in the clear.

## Configuration

| Variable | Default | Purpose |
| --- | --- | --- |
| `PUNK_ADDR` | `:8080` if `PUNK_API_KEY` is set, else `127.0.0.1:8080` | Listen address. An explicit value always wins; `punkd` logs a warning at startup if it is not a loopback address and there is no API key. The Docker image sets it to `:8080`. |
| `DATABASE_URL` | unset | PostgreSQL URL. Unset means the in-memory store. |
| `PUNK_STORAGE` | `postgres` if `DATABASE_URL` is set, else `memory` | Force a storage backend. |
| `PUNK_EXACT_SEARCH_MAX_FACTS` | `1000` | PostgreSQL only. Searches rank a scope with at most this many matching facts by exact distance, and larger scopes through the HNSW index. Duplicate checks are always exact. |
| `PUNK_API_KEY` | unset | When set, every `/api/v1/*` and `/mcp` request needs `Authorization: Bearer <key>`. Unset means no authentication, so `punkd` then listens only on loopback by default. Set it anywhere other than your laptop. |
| `EMBEDDING_PROVIDER` | `localhash` | `localhash` (tests and demos only), `openai`, `gemini`, or `ollama`. |
| `EMBEDDING_MODEL`, `EMBEDDING_DIMENSIONS` | per provider | Override the model and vector size. Changing either hides facts stored under the old ones. |
| `OPENAI_API_KEY`, `GEMINI_API_KEY` | unset | Provider credentials. |
| `OPENAI_BASE_URL`, `GEMINI_BASE_URL`, `OLLAMA_URL` | the provider's public endpoint; `http://localhost:11434` for Ollama | Provider endpoints, for proxies or self-hosted models. |
| `OLLAMA_TASK_PROMPTS` | `true` | Ollama only. Adds the query and document prompts that models such as `nomic-embed-text` were trained with, and stores facts under `<model>+prompts-v1`. Set `false` to keep facts stored by an earlier release searchable and deduplicated. See [Ollama task prompts](embeddings.md#ollama-task-prompts). |
| `PUNK_COMPANY`, `PUNK_TEAM`, `PUNK_UNIT`, `PUNK_FUNCTION`, `PUNK_USER`, `PUNK_SESSION_ID`, `PUNK_AGENT` | unset | Default caller context for `/mcp` sessions. `X-Punk-*` headers override it. REST calls ignore it. |

On start, `punkd` runs its migrations and creates the vector index for the configured dimension. It stops cleanly on `SIGINT` or `SIGTERM`.
