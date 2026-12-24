# ADR-0017: Fact Sources and Verification

- **Status**: Proposed (would amend [ADR-0006](0006-fact-lifecycle-dedup-supersede-and-ttl.md), [ADR-0015](0015-reject-secrets-on-store.md), and [ADR-0016](0016-provenance-in-mcp-result-text.md))
- **Date**: 2026-12-24

## Context

A fact says who recorded it, when, and how sure they were ([ADR-0016](0016-provenance-in-mcp-result-text.md)), but not what it is based on or whether anyone has checked it since. The server instructions tell agents to check an old fact against the current code, and two things are missing for that:

1. **Where to look.** "Checkout uses pgxpool max 20 connections" doesn't name the file that sets it. Each agent has to search for the evidence, or trust the fact.
2. **A way to record the check.** An agent that confirms a fact can't say so. The next one sees the same old date and repeats the work, or ignores a fact that is still right.

The server can't do the checking: it has no access to repositories, and calls no model apart from the embedder. The agent reading the fact often has the repository open.

## Decision

### Sources

1. **A fact may carry up to 10 sources**, given when it is stored. Each is one of:
   - a **file**: `repo` and `path`, plus an optional `commit`, the full commit ID at which the author saw it;
   - a **URL**: `url`, for evidence outside a repository, such as a runbook or a ticket.
2. **`domain.Source` is parsed at the edge** ([ADR-0008](0008-typed-domain-values.md)), and an invalid one is `ErrInvalidInput`:
   - `repo` is normalised to `host/path`, so the HTTPS and SSH forms of one remote are equal.
   - `path` is relative to the repository root, can't leave it with `..`, and can't start with `-` or hold control characters.
   - `commit` is 40 or 64 hexadecimal digits.
   - `url` is `http` or `https`, without a user name or password.
3. **Sources are optional and unchecked.** Many good facts, such as a decision made in a meeting, have none to give. The server never opens a source.
4. **Sources don't change after the store.** If the evidence moved or the fact changed, the agent supersedes the fact, which keeps the trail.
5. **Secrets are rejected in sources too**: `RejectSecrets` runs on the raw values, before they are normalised.

### Verification

6. **`verify_fact` records that the caller checked a fact and it still holds.** It sets `last_verified_at` (server time), `last_verified_by`, and `last_verified_agent`. It takes only the fact's ID; who verified comes from the caller context.
7. **There is no "failed" outcome.** The tools for that exist: supersede a fact that is wrong and has a replacement, and archive one that has none. An agent that couldn't check does nothing.
8. **Only an active, unexpired fact can be verified**, else it is `ErrConflict`. Access is by ID within the caller's company, as for `archive_fact` ([ADR-0010](0010-company-scoped-fact-access-and-team-default-listing.md)).
9. **Verifying changes nothing else about how a fact behaves**: not its ranking, confidence, or `expires_at`.
10. **Only `verify_fact` verifies.** Storing a fact doesn't, with sources or without. Nor does a write that `dedup_mode: skip` matches to an existing fact: "max 20 connections" and "max 30 connections" can be similar enough to match.

### Interfaces

| Where | Change |
| --- | --- |
| MCP | `store_fact` takes `sources`; new tool `verify_fact` (`id`, `company`), neither read-only nor destructive, and idempotent |
| REST | `sources` in `POST /api/v1/facts`; new `POST /api/v1/facts/{id}/verify` |
| CLI | `punk store --source` (repeatable); new `punk verify <id>` |
| Result text | Search and list lines add `verified=2026-12-24` and the first source with a count of the rest; `get_fact` shows every source and who verified. Both follow ADR-0016's quoting. |
| Export and import | `sources` are carried. Verification is not, as creation dates aren't today: an import is a new write. |

The server instructions gain two rules:

- When a fact comes from a file you read, store it with that file as a source.
- Before relying on a fact with sources, check them. For a file, use your own checkout: quote the path, since it is stored text, and if `git diff <commit> -- '<path>'` is empty, the evidence hasn't changed. Then call `verify_fact`, or supersede or archive the fact. Don't verify what you didn't check.

### Storage

One migration adds four columns to `facts`: `sources JSONB NOT NULL DEFAULT '[]'`, `last_verified_at TIMESTAMPTZ NULL`, and `last_verified_by` and `last_verified_agent`, both `TEXT NOT NULL DEFAULT ''`. Existing facts have no sources and have never been verified. `Store` gains `VerifyFact`, held to the shared contract in `storetest`, including a verify that races a supersede or an archive.

## Rationale & Trade-offs

- **Pros**:
  - Checking a fact goes from a search to reading one named file, often to one `git diff`.
  - One agent's check saves the next one's.
  - The server stays simple: no repository access, no model calls, no background job.
  - GitHub Copilot's memory works in a similar way: it stores citations with each memory, has the agent check them before use, and refreshes a memory that still holds.
- **Cons / Trade-offs**:
  - **A verification is a claim, not proof.** Anyone with the API key can verify anything under any name, as with `created_by`. Per-user keys would fix who, not whether they really checked.
  - Agents may skip the check, or verify without checking. The instructions are advice.
  - The cited commit never moves forward, so after the first unrelated edit to a file the diff is never empty again, and the agent has to read it.
  - Only the latest verification is kept, so a careless one hides an earlier, careful one.
  - A source is untrusted input that agents act on. The parsing rules and never fetching on the server limit this, but file names may legally hold shell characters, so an agent that pastes a path unquoted into a command can run what someone stored. One that opens a stored URL is trusting whoever stored it.
  - A signed URL without a known credential format passes the secret check.
  - Search and list lines get longer.
- **Upgrade order**: `punkd` rejects unknown request fields, so upgrade it before `punk-mcp` and `punk`. An older `punkd` answers a store with `sources` with `400`.

## Alternatives Considered

- **Keep sources in `metadata`**: needs no migration, but every agent would pick its own keys, so nothing could validate or display them.
- **Line numbers in a file source**: they go stale with any edit above them. The path and the fact's own text are enough to find the place.
- **A `fact_verifications` table**: keeps every check, at the cost of a join in every search, and nothing would read the history yet. It can be added later without changing the tools.
- **Let `verify_fact` replace the sources**: keeps the commit fresh, but lets any caller rewrite a fact's evidence without a trail.
- **Rank verified facts higher**: plausible, but we have no relevance test set to show whether it helps. Decide it with one.
- **Expire facts nobody verifies**, as Copilot does after 28 days: suits facts about one repository. Decisions and policies stay true for years, and `ttl_hours` covers facts known to be short-lived.
- **Verify on the server**: needs credentials for every repository, and a model to judge whether the code still supports the sentence.

## Open Questions

1. Should a fact with a file source but no `commit` be accepted? This proposal says yes, since the author may have read uncommitted code.
2. Is the first source on every search line worth its length, or is a count enough, with the rest in `get_fact`?

## References

- [`internal/domain/fact.go`](../../internal/domain/fact.go), [`internal/domain/secret.go`](../../internal/domain/secret.go), [`internal/store/store.go`](../../internal/store/store.go), [`internal/mcpserver/format.go`](../../internal/mcpserver/format.go)
- GitHub, [Building an agentic memory system for GitHub Copilot](https://github.blog/ai-and-ml/github-copilot/building-an-agentic-memory-system-for-github-copilot/), and the [Copilot Memory documentation](https://docs.github.com/en/copilot/concepts/agents/copilot-memory)
