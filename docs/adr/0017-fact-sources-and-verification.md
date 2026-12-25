# ADR-0017: Fact Sources and Verification

- **Status**: Accepted (amends [ADR-0002](0002-weighted-upward-cascade-per-scope-retrieval.md), [ADR-0006](0006-fact-lifecycle-dedup-supersede-and-ttl.md), [ADR-0015](0015-reject-secrets-on-store.md), [ADR-0016](0016-provenance-in-mcp-result-text.md))
- **Date**: 2026-12-24

## Context

A fact says who recorded it, when, and how sure they were ([ADR-0016](0016-provenance-in-mcp-result-text.md)), but not what it is based on or whether anyone has checked it since. The server instructions tell agents to check an old fact against the current code, and two things are missing for that:

1. **Where to look.** "Checkout uses pgxpool max 20 connections" doesn't name the file that sets it. Each agent has to search for the evidence, or trust the fact.
2. **A way to record the check.** An agent that confirms a fact can't say so. The next one sees the same old date and repeats the work, or ignores a fact that is still right.

The server can't do the checking: it has no access to repositories, and calls no model apart from the embedder. The agent reading the fact often has the repository open, and `punk` runs on the same machine. But agents also work where there is no Git at all, such as in operations or product work, so nothing here may depend on it.

## Decision

### Sources

1. **A fact may carry up to 10 sources**, given when it is stored. Each is one of:
   - a **file**: `repo`, `path`, and `commit`, the full ID of a commit where the file supports the fact. All three are required;
   - a **URL**: `url`, for evidence outside a repository, such as a runbook or a ticket.
2. **`domain.Source` is parsed at the edge** ([ADR-0008](0008-typed-domain-values.md)), and an invalid one is `ErrInvalidInput`:
   - `repo` is normalised to `host/path`, so the HTTPS and SSH forms of one remote are equal. The host is required: `acme/app` alone could be on any.
   - `path` is relative to the repository root, can't leave it with `..`, and can't start with `-` or hold control characters.
   - No field is longer than 1024 bytes, since search results show them.
   - `commit` is 40 or 64 hexadecimal digits.
   - `url` is `http` or `https`, without a user name or password.
3. **Cite a commit on the default branch.** Squash merges leave a feature branch's commits out of later clones. If the file isn't merged yet, or differs from the default branch, store the fact without that source, or wait for the merge. The server can't check this, so it is a rule for agents.
4. **Sources are optional, and the server never opens one.** Many good facts, such as a decision made in a meeting, have none to give. An agent working without Git cites a URL or nothing, and its facts are stored, found, and verified like any other. The commit is required only of a source that names a file in a repository.
5. **Sources don't change after the store.** If the evidence moved or the fact changed, the agent supersedes the fact, which keeps the trail.
6. **Secrets are rejected in sources too**: `RejectSecrets` runs on the raw values, before they are normalised.

### Verification

7. **`verify_fact` records that the caller checked a fact and it still holds.** It sets `last_verified_at` (server time), `last_verified_by`, and `last_verified_agent`; who verified comes from the caller context.
8. **It also records the commits it was checked at, where the caller has them.** `last_verified_commits` holds the last commit a check was made at for each repository, since a check reads all of a repository's files at one commit. The next check compares against it; the cited commits stay as they were. Commits are optional, because a caller may have confirmed the fact without a Git checkout, for example against the running system. A repository left out keeps its earlier entry. A commit for a repository that no file source names is `ErrInvalidInput`.
9. **There is no "failed" outcome.** The tools for that exist: supersede a fact that is wrong and has a replacement, and archive one that has none. An agent that couldn't check does nothing.
10. **Only an active, unexpired fact can be verified**, else it is `ErrConflict`. Access is by ID within the caller's company, as for `archive_fact` ([ADR-0010](0010-company-scoped-fact-access-and-team-default-listing.md)).
11. **Verifying doesn't change a fact's confidence or `expires_at`.** Its one other effect is on ranking, below. `updated_at` stays too, since the fact itself hasn't changed.
12. **Only a verify call verifies.** Storing a fact doesn't, with sources or without. Nor does a write that `dedup_mode: skip` matches to an existing fact: "max 20 connections" and "max 30 connections" can be similar enough to match.

### Ranking

13. **Unverified facts are stored and found as usual, but score slightly lower.** A fact that was never verified has its score multiplied by `0.95`:

    `final_score = similarity * scope_weight * verification_weight`

    - **It never hides a fact by itself.** `min_similarity` still applies to the raw similarity, so the weight only affects order, and which facts fit within `limit`. As with scope weights, that is among the candidates each scope contributes by similarity (twice `limit`).
    - **It never reverses scope order between equally similar facts.** Each default scope weight is at most 0.944 of the one before it, so an unverified team fact still beats an equally similar verified unit fact. That is why the weight is no lower.
    - **Nothing moves on upgrade.** Every existing fact starts unverified, so all scores drop alike.
14. **Search results report `verification_weight`** next to `scope_weight`, so a score can still be explained. A REST search can override it with `unverified_weight`, from 0 to 1, where 1 turns it off.
15. **Duplicate detection ignores it.** It compares plain similarity, as now.

### Checking commits locally

16. **`punk verify <id>` compares each file source with a local checkout.** It reports one of:

    | Result | Meaning |
    | --- | --- |
    | unchanged | The path holds the same content now as at the last verified commit, or at the cited one if the fact was never verified |
    | changed | The content differs. Read the file before deciding. |
    | missing | The path no longer exists |
    | no baseline | The file exists now, but the checkout doesn't have the earlier commit (a shallow clone, or a commit lost to a squash merge) or its files (a partial clone), or the file isn't in it. Read the file, as if it had changed. |
    | not compared | There is nothing to compare with: the folder isn't a Git repository, no checkout matches, `git` isn't installed, there is no default branch, or a partial clone lacks the current files. This is a normal result, not an error. |

    URL sources are listed for the reader to check.
17. **"Now" is the default branch as the checkout last fetched it** (such as `origin/HEAD`, or `--ref`), not the working tree, which may hold unmerged work. The remote is the one that matches the source. Some clones don't record its default branch; `punk` then asks for `--ref` instead of guessing. It doesn't fetch; it prints the commit it compared with and its date.
18. **The checkout is the current directory's repository**, or another given with `--repo-dir` (repeatable), if a remote matches the source's `repo` after the same normalisation.
19. **It compares Git object IDs** (`<commit>:<path>` at both commits), so no diff tool runs. `punk` starts `git` directly, with no shell, so a stored path can't run a command.
20. **By default it only reports. `--confirm` records the verification**, with the commits it compared with. It is refused only if a file is missing. A file that changed, has no baseline, or was not compared doesn't block it, since the caller may have checked another way; `punk` says which files it did not compare, and records no commit for their repositories. "Unchanged" alone doesn't verify: the fact may have been wrong from the start.

### Interfaces

| Where | Change |
| --- | --- |
| MCP | `store_fact` takes `sources`; new tool `verify_fact` (`id`, `commits`, `company`), neither read-only nor destructive, and idempotent |
| REST | `sources` in `POST /api/v1/facts`; new `POST /api/v1/facts/{id}/verify`, taking `commits`; `unverified_weight` in `POST /api/v1/facts/search` |
| CLI | `punk store --source` (repeatable: a URL, or `host/repo:path@commit`); new `punk verify <id>` with `--confirm`, `--repo-dir`, and `--ref` |
| Result text | Search and list lines add `verified=2026-12-24` and the first source with a count of the rest; `get_fact` shows every source, who verified, and the last commit checked for each repository. Both follow ADR-0016's quoting. |
| Export and import | `sources` are carried. Verification is not, as creation dates aren't today: an import is a new write. |

The server instructions gain two rules:

- When a fact comes from a file you read in a Git repository, store it with that file as a source, citing a commit on the default branch that has the same content. Without Git, cite a URL if there is one, or store the fact without sources.
- Before relying on a fact with sources, check them. Run `punk verify <id>` if you have it; it works outside a Git repository too, but then compares nothing. Otherwise compare the file in your own checkout with the last verified commit, or the cited one, and quote the path, since it is stored text. Read the file if it changed. Then verify the fact, giving the commit you checked if you have one, or supersede or archive it. Don't verify what you didn't check, or a fact you have just stored.

### Storage

One migration adds five columns to `facts`: `sources JSONB NOT NULL DEFAULT '[]'`, `last_verified_at TIMESTAMPTZ NULL`, `last_verified_by` and `last_verified_agent`, both `TEXT NOT NULL DEFAULT ''`, and `last_verified_commits JSONB NOT NULL DEFAULT '{}'`, which maps a repository to a commit and is merged, not replaced, by each verification. Existing facts have no sources and have never been verified. `Store` gains `VerifyFact`, held to the shared contract in `storetest`, including a verify that races a supersede or an archive.

## Rationale & Trade-offs

- **Pros**:
  - Checking a fact goes from a search to one command, plus reading the named file if it changed.
  - With a commit on every file source, each one can be compared with today's code.
  - One agent's check saves the next one's, and lifts the fact above similar ones nobody has checked.
  - The server stays simple: no repository access, no model calls, no background job. `punk` uses the `git` already on the machine, if there is one.
  - GitHub Copilot's memory works in a similar way: it stores citations with each memory, has the agent check them before use, and refreshes a memory that still holds.
- **Cons / Trade-offs**:
  - **A verification is a claim, not proof.** Anyone with the API key can verify anything under any name, as with `created_by`. Per-user keys would fix who, not whether they really checked.
  - **Ranking now rests partly on that claim.** Someone could verify a false fact to lift it. The small weight limits what they gain.
  - Agents may skip the check, or verify without checking. The instructions are advice.
  - A new fact ranks slightly below an old verified one that says the opposite, until someone checks it. Superseding the old fact avoids this; storing next to it doesn't.
  - A verification counts the same however old it is. Readers see its date, but the score doesn't use it.
  - The weight is a judgment, not a measurement. It should be revisited once there is a relevance test set, as should the scope weights.
  - The server checks only the form of a commit, not that it exists or holds the file. `punk verify` finds a bad one, but only when someone runs it.
  - A fact learned from unmerged code can't cite it yet.
  - Any edit to a file counts as a change, even far from the lines that matter, and a renamed file counts as missing.
  - The default branch is only as fresh as the last fetch.
  - A verification without a commit can't be told apart by how it was made, and the next comparison still starts from the older commit.
  - Agents without `punk`, such as remote ones connected straight to `/mcp`, compare commits themselves.
  - Only the latest verification is kept, so a careless one hides an earlier, careful one.
  - A source is untrusted input that agents act on. The parsing rules and never fetching on the server limit this, but file names may legally hold shell characters, so an agent that pastes a path unquoted into a command, instead of using `punk verify`, can run what someone stored. One that opens a stored URL is trusting whoever stored it.
  - A signed URL without a known credential format passes the secret check.
  - Search and list lines get longer.
- **Upgrade order**: `punkd` rejects unknown request fields, so upgrade it before `punk-mcp` and `punk`. An older `punkd` answers a store with `sources` with `400`.

## Alternatives Considered

- **A free-text source**, such as "Ops handbook, section 3": would let agents without Git or a URL name their evidence, but nothing could validate or compare it. The fact's own text can name it for now.
- **Keep sources in `metadata`**: needs no migration, but every agent would pick its own keys, so nothing could validate or display them.
- **An optional commit**: accepts evidence from unmerged code, but leaves nothing to compare such a source with, so every check is a full read.
- **Require a commit to verify**: gives every verification a baseline, but shuts out callers without a checkout of every cited repository, who may still know that the fact holds.
- **Line numbers in a file source**: they go stale with any edit above them. The path and the fact's own text are enough to find the place.
- **A `fact_verifications` table**: keeps every check, at the cost of a join in every search, and nothing would read the history yet. It can be added later without changing the tools.
- **Let `verify_fact` replace the sources**: also keeps the commit fresh, but lets any caller rewrite a fact's evidence without a trail.
- **Leave ranking alone until there is a relevance test set**: safer, but gives nobody a reason to verify, and lets unchecked facts crowd out checked ones meanwhile.
- **A stronger weight, such as 0.8**: would put equally similar verified unit and function facts above an unverified team fact, against [ADR-0002](0002-weighted-upward-cascade-per-scope-retrieval.md).
- **Hide unverified facts, or refuse to store them**: loses most new knowledge, since every fact starts unverified.
- **Lower a verification's weight as it ages**: fits facts about code, but not lasting policies, and adds a second number to guess.
- **Expire facts nobody verifies**, as Copilot does after 28 days: suits facts about one repository. Decisions and policies stay true for years, and `ttl_hours` covers facts known to be short-lived.
- **Check commits on the server**: callers couldn't skip it, but it needs credentials for every repository and Git host, rules so that it doesn't reveal private repositories, and handling for rate limits and outages. It would still prove only that the file exists or hasn't changed, not that it supports the fact.
- **Run the local check inside `punk-mcp`**: saves the agent a command, but a stdio server isn't always started in the repository, and `/mcp` on `punkd` could not offer the same tool.
- **Show only a count of sources in search and list lines**: keeps them shorter, but an agent would need a `get_fact` call for each fact to learn where to look.

## References

- [`internal/domain/fact.go`](../../internal/domain/fact.go), [`internal/domain/secret.go`](../../internal/domain/secret.go), [`internal/store/store.go`](../../internal/store/store.go), [`internal/mcpserver/format.go`](../../internal/mcpserver/format.go)
- GitHub, [Building an agentic memory system for GitHub Copilot](https://github.blog/ai-and-ml/github-copilot/building-an-agentic-memory-system-for-github-copilot/), and the [Copilot Memory documentation](https://docs.github.com/en/copilot/concepts/agents/copilot-memory)
