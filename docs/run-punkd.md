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

This runs the latest released image. Add `--build` to run your checkout instead. Compose then keeps using that build, until `docker compose pull` fetches the release again.

Compose publishes `punkd`, PostgreSQL, and Ollama on `127.0.0.1` only. To let other machines reach `punkd`, set `PUNK_API_KEY` and `PUNK_BIND=0.0.0.0`.

## Run it for a team

Use PostgreSQL + pgvector and a real [embedding provider](embeddings.md):

```bash
docker compose up -d postgres
```

Generate the API key first and keep it. It opens everything, so keep it for running the server, and [give each team its own key](#give-each-team-a-key).

```bash
export PUNK_API_KEY="$(openssl rand -hex 32)"
```

```bash
DATABASE_URL="postgres://punkrecords:punkrecords@localhost:5432/punkrecords?sslmode=disable" \
EMBEDDING_PROVIDER=openai OPENAI_API_KEY=sk-... \
go run ./cmd/punkd
```

Then [model your org](model-your-org.md) and [connect agents](connect-agents.md).

On Kubernetes, use [the Helm chart](kubernetes.md) instead.

## Upgrade

Upgrade `punkd` before `punk` and `punk-mcp`. It rejects request fields it doesn't know, so a newer client can fail against an older `punkd`. Migrations run when it starts.

With Docker Compose, get the latest release with `docker compose pull`, then run your `docker compose up` command again. Set `PUNK_IMAGE` to stay on one version, such as `ghcr.io/vss96/punk-records:0.3.0`.

### Speed up older facts

v0.3.0 and earlier stored facts in a layout that is slower to search. Newer versions store new facts so that duplicate checks, and searches of teams with up to 2,500 facts, take about half the time. Older facts keep working as they are. To convert them too, run this once in the database, after the upgrade:

```sql
VACUUM FULL facts;
```

Nothing can read or store facts while it runs, and it needs free disk space for a second copy of the table and its indexes. In a test with 64,000 facts it took 35 to 41 seconds.

If you change the embedding model, you don't need this: [`punk reembed`](cli.md#reembed) stores each fact it embeds again in the new layout.

## Security

### Who can do what

`PUNK_API_KEY` opens everything: whoever holds it can act as any caller, in any company. Named keys open less. Each has a role, and a member or maintainer key belongs to one team:

| | Member | Maintainer | Admin, or `PUNK_API_KEY` |
| --- | --- | --- | --- |
| Read every team's facts in the company | Yes | Yes | Yes |
| Add, supersede, or archive the key's own team's facts | Yes | Yes | Yes |
| Add or supersede unit, function, and company facts | [Proposes it](#review-wider-facts) | Yes | Yes |
| Archive those, and review proposed ones | No | Yes | Yes |
| Change another team's facts | No | No | Yes |
| Verify facts | Own team's and wider ones | Own team's and wider ones | Yes |
| Change the org, manage keys, reach other companies | No | No | Yes |

Everyone in a company can read all of it, so keep confidential information out of facts. A fact records the name of the key it was written with, next to the user and agent the caller claimed to be.

### Give each team a key

With `PUNK_API_KEY` set to `punkd`'s own key:

```bash
punk keys create checkout-agents --company acme --team checkout
punk keys create checkout-lead --company acme --team checkout --role maintainer
```

Each prints a secret once. Use it as `PUNK_API_KEY` for [that team's agents](connect-agents.md), or as `Authorization: Bearer <secret>`. The database keeps only a hash of it.

- Give agents member keys. `punkd` can't tell a person from an agent with the same key, so a maintainer key in an agent's settings lets the agent change what every team relies on.
- `punk keys revoke <name>` cuts a key off from its next request. Its name can't be used again, because facts refer to it.
- `punkd` won't start without `PUNK_API_KEY` while its database has keys in use, since it would then let anyone in. It checks this only at startup, so before you create the first key, make sure every `punkd` that shares the database has `PUNK_API_KEY` set.
- `punkd` won't start with one of these secrets as its own `PUNK_API_KEY` either, since that would give a team's agents full access.

### Review wider facts

A unit, function, or company fact reaches other teams' agents, so one stored with a member key waits until someone with a maintainer or admin key approves it. Until then, searches and listings leave it out.

```bash
punk review list                # what waits, oldest first, and what each would replace
punk review approve <fact-id>   # publish it, and retire the fact it replaces
punk review reject <fact-id>    # archive it
```

- Nobody is notified, so look at the list regularly. A fact nobody reviews is one nobody finds.
- Any maintainer in the company can review any of its proposed facts. The fact records which key decided, and when.
- Agents can't approve facts over MCP. Keep maintainer keys out of their settings, since an agent with a shell and such a key could run `punk review`.

### Use TLS beyond localhost

`punkd` serves plain HTTP. Anywhere other than your own machine, put it behind a TLS-terminating reverse proxy and give clients the `https://` address, so the API key isn't sent in the clear.

## Configuration

| Variable | Default | Purpose |
| --- | --- | --- |
| `PUNK_ADDR` | `:8080` if `PUNK_API_KEY` is set, else `127.0.0.1:8080` | Listen address. An explicit value always wins; `punkd` logs a warning at startup if it is not a loopback address and there is no API key. The Docker image sets it to `:8080`. |
| `DATABASE_URL` | unset | PostgreSQL URL. Unset means the in-memory store. |
| `PUNK_STORAGE` | `postgres` if `DATABASE_URL` is set, else `memory` | Force a storage backend. |
| `PUNK_EXACT_SEARCH_MAX_FACTS` | `2500` | PostgreSQL only. Searches rank a scope with at most this many matching facts by exact distance, and larger scopes through the HNSW index. Duplicate checks are always exact. |
| `PUNK_API_KEY` | unset | When set, every `/api/v1/*` and `/mcp` request needs `Authorization: Bearer <key>`, with this key or [one you created](#give-each-team-a-key). Unset means no authentication, so `punkd` then listens only on loopback by default. Set it anywhere other than your laptop. |
| `EMBEDDING_PROVIDER` | `localhash` | `localhash` (tests and demos only), `openai`, `gemini`, or `ollama`. |
| `EMBEDDING_MODEL`, `EMBEDDING_DIMENSIONS` | per provider | Override the model and vector size. Changing either hides facts stored under the old ones until you run [`punk reembed`](cli.md#reembed). |
| `OPENAI_API_KEY`, `GEMINI_API_KEY` | unset | Provider credentials. |
| `OPENAI_BASE_URL`, `GEMINI_BASE_URL`, `OLLAMA_URL` | the provider's public endpoint; `http://localhost:11434` for Ollama | Provider endpoints, for proxies or self-hosted models. |
| `OLLAMA_TASK_PROMPTS` | `true` | Ollama only. Adds the query and document prompts that models such as `nomic-embed-text` were trained with, and stores facts under `<model>+prompts-v1`. Set `false` to keep facts stored by an earlier release searchable and deduplicated. See [Ollama task prompts](embeddings.md#ollama-task-prompts). |
| `PUNK_COMPANY`, `PUNK_TEAM`, `PUNK_UNIT`, `PUNK_FUNCTION`, `PUNK_USER`, `PUNK_SESSION_ID`, `PUNK_AGENT` | unset | Default caller context for `/mcp` sessions. `X-Punk-*` headers override it. REST calls ignore it. |

On start, `punkd` runs its migrations and creates the vector index for the configured dimension. It stops cleanly on `SIGINT` or `SIGTERM`.
