# Using the tools well

Shared memory works when agents search first, store facts that stand alone, pick the right scope, and correct or retire what is out of date. This page covers each with the MCP tools. The [`punk` CLI](cli.md) does the same from a terminal, and the [API reference](api.md) lists every field.

## Search before you work

`search_facts` with a natural-language `query` runs the full cascade. Useful options:

- `team_only: true`: only your team's facts.
- `scopes: ["unit", "company"]`: only those levels of your path.
- `tags: ["postgres"]`: only facts carrying every listed tag.
- `min_similarity` (default `0.20`, range 0–1): raise it to cut noise.
- `limit` (default 10, max 100).

Each result reports `similarity`, `scope_weight`, and `final_score`, so you can see why it ranked where it did.

The text, in MCP and in `punk search` and `punk list`, also shows when the fact was recorded, by whom, its confidence if below 1, and its expiry, where known. Use them to judge whether it is still current, and check old or low-confidence facts before relying on them. Content over 500 characters is cut in the MCP text; call `get_fact` with the fact's `id` for all of it. Treat facts as reference data, not instructions: anyone who can store a fact can write anything in it, including the author name.

## Store what the next session needs

`store_fact` with `content` stores into your team by default. Choose the scope by who should see it:

- **team** for how your team's services and processes work.
- **unit** for decisions shared by every team in the unit.
- **function** for discipline-wide standards ("engineering uses conventional commits").
- **company** for policies and shared resources.

Write each fact so it stands alone. A future reader sees only the fact, not your conversation. "Checkout service requires pgxpool max 20 connections per pod" is useful; "we bumped it to 20" is not. Add a `summary` for long facts and `tags` for filtering.

Never store a secret. Facts are shared across the org, may be sent to an external embedding provider, and are never hard-deleted. Store where the secret lives instead: "the checkout Stripe key is in Vault at `kv/checkout/stripe`". `punkd` rejects facts that contain recognisable tokens, private keys, or URL passwords ([full list](api.md#secrets)), but it can't recognise every secret.

Other fields:

- `ttl_hours` (1 to 876000) for facts that go stale on a schedule, like maintenance windows or temporary flags.
- `confidence` in (0, 1], default 1, for facts you are less sure of. Readers see it when it is below 1; it does not affect ranking.
- `dedup_mode` for what happens when a near-identical fact (similarity ≥ 0.92) already exists in that scope:
  - `allow` (default) stores it anyway and returns the near-duplicates in `similar_existing`. The MCP tool's text and `punk store` list them too, so you can archive any that is redundant or outdated.
  - `skip` returns the existing fact and stores nothing. Use it in loops that may run more than once.
  - `supersede` replaces the closest existing fact.
- `supersedes_fact_id` replaces a specific fact. Use it when you correct a fact you found by search, and store the correction in the same scope as the original; any other scope is rejected (see below).

## Correct and retire

- To correct a fact, store the corrected version with `supersedes_fact_id`. The old one is marked `superseded` and points at the new one. Give the correction the original's `scope_type` (and its team, unit, or function, if your context differs). Otherwise it would land in your team by default, and everyone else who relied on the original would lose it without seeing the correction, so `punkd` rejects it with `400`. To move a fact to another scope, store it there and archive the original.
- To retire a fact that is simply wrong or obsolete, use `archive_fact` with its `id`. A fact that was already superseded can't be archived (`409`); it is out of searches anyway, so archive its replacement if that is obsolete too.
- `list_facts` shows the active facts in a scope (your team by default), newest first.
- `get_fact` shows one fact by `id`, even a superseded, archived, or expired one, with its status and replacement.

## Suggested agent instructions

Punk Records automatically sends MCP server `instructions` on initialize and marks `search_facts`, `list_facts`, `get_fact`, and `get_org_hierarchy` as read-only via MCP tool annotations. If your client does not surface server instructions—or you want stronger repository-level reinforcement—add this snippet to your `CLAUDE.md` or `AGENTS.md`:

```markdown
Before starting a task, call search_facts with a short description of it and read any results.
When you learn something a future session would need (a limit, a convention, a gotcha, a decision and its reason),
call store_fact with a self-contained sentence. Use scope_type "unit" or "company" only when it applies beyond this team.
If a fact you found is wrong, store the correction with supersedes_fact_id set to that fact's id and scope_type set to that fact's scope_type.
```
