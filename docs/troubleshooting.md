# Troubleshooting

Start with `punk doctor`: it checks that `punkd` is reachable, that the API key works, that your company, team, and function exist, and that the embedding provider answers. The last two need `PUNK_COMPANY`.

| Symptom | Cause and fix |
| --- | --- |
| Connection refused from another machine | Without `PUNK_API_KEY`, `punkd` listens only on `127.0.0.1`. Set `PUNK_API_KEY` (recommended), or set `PUNK_ADDR` explicitly. With Docker Compose, set `PUNK_API_KEY` and `PUNK_BIND=0.0.0.0` instead. |
| `401 Unauthorized` | `PUNK_API_KEY` is set on `punkd`; send `Authorization: Bearer <key>` (or set `PUNK_API_KEY` for `punk-mcp`). The key is that one, or one from `punk keys create`. |
| `401` with a key that used to work | It was revoked. An admin can see that in `punk keys list`, and create a new one. |
| `403 forbidden` | The key may not do this, and the message says why. A member key changes only its own team's facts, and proposes wider ones; see [Who can do what](run-punkd.md#who-can-do-what). |
| `punkd` stops with `refusing to start without authentication` | Its database has API keys in use, but `PUNK_API_KEY` isn't set. Set it. |
| `punkd` stops with `PUNK_API_KEY is a secret from "punk keys create"` | It was given a team's key as its own, perhaps from your shell. Give it one that nobody else has. |
| `503` with `the embedding provider can't be reached, refused the request, or returned an unusable vector` | `punkd` runs, but can't turn text into vectors. Its log says why: often Ollama isn't running, the model isn't pulled (`ollama pull embeddinggemma`), the OpenAI or Gemini key is wrong, or `EMBEDDING_DIMENSIONS` doesn't match the model. |
| `404 not found` when storing or searching | A company, team, unit, or function in the caller context doesn't exist: the org isn't seeded, or a slug is misspelled. See [Model your org](model-your-org.md). |
| `404 not found` when getting, archiving, or verifying a fact by `id` | The fact doesn't exist, or it belongs to a different company than the one in your context. Check `company` / `X-Punk-Company`. |
| `400` with `company slug is required` | The call has no company. Set `PUNK_COMPANY` / `X-Punk-Company`, or pass `company`. |
| `400` with `scope_type is required when no team is in context` or `scope needs a team` | The call (a store or a listing) has no team. Set `PUNK_TEAM` / `X-Punk-Team`, pass `team`, or pick another `scope_type`. |
| `400` with `team "x" belongs to unit "a", not "b"` | The context names both a team and a unit that disagree. Drop the unit; it is derived from the team. |
| `400` on `confidence`, `ttl_hours`, `min_similarity`, `weights`, `unverified_weight`, or `sources` | The value is out of range; see [the API reference](api.md#error-mapping). |
| `400` with `... contains a GitHub token` (or another kind of secret) | The named field holds a credential. Replace it with a reference to where the secret lives, and rotate the secret if it was real. `punk import` names the fact by its position in the file and stores nothing from that file. |
| `punk import` fails with `company "x" is not "y", the company set by --company or PUNK_COMPANY` | The fact at that position names another company, and nothing was stored. Correct the file or your company, or pass `--allow-cross-company` if the file is meant to span companies. |
| `400` with `supersedes_fact_id ... is in scope ..., but the new fact is in ...` | A fact can only be superseded from its own scope. Pass the original's `scope_type`, and its `team`, `unit`, or `function` if your context differs. |
| `409` with `supersedes_fact_id ... is superseded, not active` (or `archived`), or `near-duplicate fact ..., picked by dedup_mode supersede, was superseded or archived` | The fact was already replaced or retired, perhaps by another session just now. With `dedup_mode: supersede`, the server picked the near-duplicate itself and another write retired it between that search and this store; nothing was stored. Search again and supersede the current fact instead. To keep both facts, store again with `dedup_mode: allow` and no `supersedes_fact_id`: with `dedup_mode: supersede` the store can still pick a near-duplicate and replace it. |
| `400` with `unknown field "sources"`, `404 page not found` from `punk verify` or `punk reembed`, or `405` from `punk import` | `punkd` is older than the client. Upgrade `punkd` first. |
| `409` when verifying a fact | The fact is superseded, archived, or expired. `get_fact` shows its status and any replacement. |
| `punk verify` says `not compared` | It found nothing to compare with, and says why. Run it inside a clone of the cited repository, or pass `--repo-dir`. If the clone doesn't record its remote's default branch, pass `--ref origin/main`. URLs are always `not compared`. |
| `409` when approving a fact | It was already reviewed, it has expired, or the fact it replaces was retired meanwhile. In the last case, reject it, and propose it again without that fact. |
| `409` with `waits for review, so it cannot be archived` | Use `punk review reject <id>`, which records who decided. |
| Search finds nothing you know exists | Check the fact's scope is on your path, `min_similarity` isn't too high, and the fact was embedded by the model `punkd` uses now (`embedding_model` on the fact); after a change of model, run [`punk reembed`](cli.md#reembed). Superseded, archived, and expired facts never appear, nor do proposed ones until they are [approved](run-punkd.md#review-wider-facts). |
| Facts vanish after a restart | `punkd` is using the in-memory store. Set `DATABASE_URL`, and unset `PUNK_STORAGE` (or set it to `postgres`): `PUNK_STORAGE=memory` wins over `DATABASE_URL`. |
