# API & MCP Reference

## Authentication & Context Headers

- **Auth**: Set `PUNK_API_KEY` on `punkd` to require `Authorization: Bearer <token>` on all `/api/v1/*` endpoints and `/mcp`. `GET /healthz` is always unauthenticated.
- **Org Context Headers**: `punkd` accepts optional `X-Punk-*` headers on REST fact endpoints and `/mcp` sessions:
  - `X-Punk-Company`
  - `X-Punk-Team`
  - `X-Punk-Unit`
  - `X-Punk-Function`
  - `X-Punk-User`
  - `X-Punk-Session-ID`
  - `X-Punk-Agent`

Each field of the caller context comes from the first place that sets it:

- **REST**: request body (or query parameters on `GET /api/v1/facts`, `GET /api/v1/facts/{id}`, and `POST /api/v1/facts/{id}/archive`), then `X-Punk-*` headers.
- **MCP over `/mcp`**: tool arguments, then the session's `X-Punk-*` headers, then `punkd`'s `PUNK_*` environment defaults.
- **MCP over stdio**: tool arguments, then `punk-mcp`'s `PUNK_*` environment defaults.

`punkd`'s `PUNK_*` defaults never apply to REST calls.

## Error Mapping

| Domain Error | HTTP Status | Description |
| --- | --- | --- |
| `domain.ErrInvalidInput` | `400 Bad Request` | Missing required fields, an invalid UUID or `scope_type`, a scope the caller context can't fill, a team/unit mismatch, or a value out of range (see below). |
| `domain.ErrUnauthorized` | `401 Unauthorized` | Missing or invalid Bearer token when `PUNK_API_KEY` is configured. |
| `domain.ErrNotFound` | `404 Not Found` | Company, unit, team, function, fact, or `supersedes_fact_id` does not exist, or the fact is not on the caller's path. |
| `domain.ErrConflict` | `409 Conflict` | Database uniqueness constraint violation. |
| Unexpected errors | `500 Internal Server Error` | Unhandled storage or embedding failure. |

Value ranges checked on every request:

| Field | Accepted |
| --- | --- |
| `content` (store), `query` (search) | non-blank |
| `confidence` | `0` (meaning the default, `1`) or a number in `(0, 1]` |
| `ttl_hours` | omitted, or `1` to `876000` (100 years) |
| `dedup_mode` | `allow` (or omitted), `skip`, `supersede` |
| `min_similarity` | `0` to `1` |
| `weights` | every weight finite and `>= 0` |
| `scopes`, `scope_type` | `team`, `unit`, `function`, `company`; each must be on the caller's path |

---

## HTTP REST Endpoints

### Health

- **`GET /healthz`** → `200 OK`
  ```json
  {"status": "ok"}
  ```

### Organization Hierarchy

- **`POST /api/v1/companies`** — Upsert a company.
  - Body: `{"slug": "acme", "name": "Acme Corp"}`
- **`GET /api/v1/companies`** — List companies (`{"companies": [...]}`).
- **`POST /api/v1/companies/{company}/units`** — Upsert a unit in `{company}`.
  - Body: `{"slug": "payments", "name": "Payments Unit"}`
- **`GET /api/v1/companies/{company}/units`** — List units (`{"units": [...]}`).
- **`POST /api/v1/companies/{company}/teams`** — Upsert a team under a unit.
  - Body: `{"unit_slug": "payments", "slug": "checkout", "name": "Checkout Team"}`
- **`GET /api/v1/companies/{company}/teams`** — List teams (`{"teams": [...]}`).
- **`POST /api/v1/companies/{company}/functions`** — Upsert a cross-cutting function.
  - Body: `{"slug": "engineering", "name": "Engineering"}`
- **`GET /api/v1/companies/{company}/functions`** — List functions (`{"functions": [...]}`).
- **`GET /api/v1/companies/{company}/org`** — Return full `OrgHierarchy` (`company`, `units`, `teams`, `functions`).

### Facts

#### `POST /api/v1/facts`
Store a new fact (`201 Created`, or `200 OK` when `deduplicated: true`).

Request body:
```json
{
  "context": {
    "company": "acme",
    "team": "checkout",
    "function": "engineering",
    "user": "alice",
    "session_id": "session-1",
    "agent": "claude-code"
  },
  "scope_type": "team",
  "content": "Checkout service requires pgxpool max 20 connections per pod",
  "summary": "Checkout pgxpool cap",
  "tags": ["postgres", "checkout"],
  "metadata": {"service": "checkout-api"},
  "confidence": 0.95,
  "ttl_hours": 720,
  "supersedes_fact_id": null,
  "dedup_mode": "allow"
}
```
- `scope_type`: `team` (default when `context.team` is set), `unit`, `function`, or `company`.
- `dedup_mode`: `allow` (default), `skip` (returns existing fact if similarity `>= 0.92`), or `supersede` (marks top match `>= 0.92` as `superseded`).

#### `POST /api/v1/facts/search`
Weighted upward cascade semantic search (`200 OK`).

Request body:
```json
{
  "context": {
    "company": "acme",
    "team": "checkout",
    "function": "engineering"
  },
  "query": "postgres connection pool limit",
  "team_only": false,
  "scopes": [],
  "tags": ["postgres"],
  "limit": 10,
  "min_similarity": 0.20,
  "weights": {"team": 1.0, "unit": 0.9, "function": 0.85, "company": 0.78}
}
```
Response:
```json
{
  "results": [
    {
      "fact": {
        "id": "...",
        "scope_type": "team",
        "scope_slug": "checkout",
        "content": "Checkout service requires pgxpool max 20 connections per pod",
        "tags": ["postgres", "checkout"],
        "confidence": 0.95,
        "status": "active",
        "embedding_model": "localhash-v1-256",
        "embedding_dim": 256
      },
      "similarity": 0.84,
      "scope_weight": 1.0,
      "final_score": 0.84
    }
  ]
}
```

#### `GET /api/v1/facts`
List active facts in one scope (`200 OK`).
- Query params: `company`, `team`, `unit`, `function`, `scope_type`, `tag`, `limit` (default `50`, max `200`), `offset`.
- `scope_type` defaults to `team`, the caller's own team. With no `scope_type` and no team in context the request is `400` (`scope_type is required when no team is in context`); there is no listing across every scope of a company.

#### `GET /api/v1/facts/{id}`
Fetch a single fact on the caller's path by UUID (`200 OK`): a fact of the caller's team, unit, function, or company.
- Query params: `company`, `team`, `unit`, `function`, each falling back to its `X-Punk-*` header. With no company the request is `400`.
- A fact of another company, or of a scope off the caller's path (a sibling team, another function), is `404`, exactly like a missing one.

#### `POST /api/v1/facts/{id}/archive`
Mark a fact on the caller's path `archived` (`200 OK`, `{"status": "archived"}`).
- The context is named as for `GET /api/v1/facts/{id}`; a fact off the caller's path is `404` and is left unchanged.

---

## MCP Interface

Available both over **Streamable HTTP** (`POST/GET /mcp` on `punkd`) and **stdio** (`punk-mcp` forwarding to `PUNK_URL`).

| Tool | Purpose | Key Arguments |
| --- | --- | --- |
| `search_facts` | Weighted upward cascade search (`team > unit > function > company`). | `query` (required), `team_only`, `scopes`, `tags`, `limit`, `min_similarity`, org overrides (`company`, `team`, `unit`, `function`) |
| `store_fact` | Store and embed a fact (defaults to `team` scope). | `content` (required), `scope_type`, `summary`, `tags`, `metadata`, `confidence`, `ttl_hours`, `supersedes_fact_id`, `dedup_mode`, context overrides |
| `list_facts` | List active facts in a scope (defaults to `team`). | `scope_type`, `tag`, `limit`, `offset`, org overrides |
| `archive_fact` | Archive an outdated or incorrect fact on the caller's path. | `id` (required UUID), context overrides |
| `get_org_hierarchy` | Inspect available units, teams, functions, and active session defaults. | `company` (optional override) |

Note: All MCP tool responses populate both human-readable `TextContent` and schema-validated `StructuredContent` using string-encoded UUIDs.
