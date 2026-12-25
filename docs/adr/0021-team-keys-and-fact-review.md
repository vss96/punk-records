# ADR-0021: Team Keys, Open Reading, and Review of Wider Facts

- **Status**: Accepted (amends [ADR-0001](0001-matrix-org-hierarchy-and-scope-isolation.md) and [ADR-0010](0010-company-scoped-fact-access-and-team-default-listing.md))
- **Date**: 2026-12-25

## Context

`punkd` has one shared API key and takes the company, team and user from request headers and fields, so anyone holding the key can act as anyone. They can write under another team's name, archive any team's facts, reach another company on the same server, and publish a company-wide fact that every team's agents then follow. [ADR-0010](0010-company-scoped-fact-access-and-team-default-listing.md) left both gaps open: who may change a fact inside a company, and keys that hold against a dishonest caller.

Teams that don't fully trust each other may share one server. The product is still for sharing information, so the answer cannot be to wall teams off.

## Decision

1. **Named keys.** A key has a name, a role, a company and a team (an admin key has neither). `punk keys` creates, lists and revokes them. The secret is 32 random bytes, shown once; only its SHA-256 hash is stored. Revoking takes effect on the next request.
2. **The key decides who the caller is.** Its company always applies, and a request that names a different one is refused. Its team is the default, and the only team a member or maintainer key can write for. Every fact records the name of the key that wrote it. The user and agent names stay claims.
3. **Reading is open within the company.** Any key can search, list or get any team's facts in its company. A search still covers the caller's own path (team, unit, functions, company) unless the request names another team.
4. **Roles limit changes.**

   | Action | Member | Maintainer | Admin |
   | --- | --- | --- | --- |
   | Add, supersede or archive own team's facts | Yes | Yes | Yes |
   | Change another team's facts | No | No | Yes |
   | Add a unit, function or company fact | Proposes it | Yes | Yes |
   | Approve, supersede or archive those | No | Yes | Yes |
   | Verify | Own team's and wider facts | Own team's and wider facts | Any |
   | Change the org structure, manage keys | No | No | Yes |
   | Reach another company | No | No | Yes |

5. **Wider facts from member keys wait for review.** They are stored with a new status, `proposed`, which searches and default listings leave out. Proposing nearly the same fact again returns the waiting one. A maintainer approves or rejects it with `punk review`. Approval publishes the fact and retires the one it supersedes in one transaction; if that one is no longer active, approval is a conflict. Rejection archives the proposal. Both record the reviewer's key name and the time.
6. **Approval is not an MCP tool.** It is in the CLI and REST API only.
7. **Checks live in the service.** The HTTP layer turns the bearer token into a caller identity, and `service.Service` applies the rules, so REST, the CLI and both MCP transports agree. An MCP session belongs to the key that opened it.
8. **`PUNK_API_KEY` is the admin key.** With no other keys created, nothing changes, and existing facts stay active.

## Rationale & Trade-offs

- **Pros**:
  - A wrong or planted fact can reach other teams' agents only after someone with a maintainer key has let it through.
  - Teams keep learning from each other, and searches get no noisier.
  - Teams can be added and cut off without a restart or a new key for everyone else.
- **Cons / Trade-offs**:
  - Nothing confidential belongs in a fact, since the whole company can read it.
  - A wider fact is not found until someone reviews it, so a neglected queue means knowledge that nobody sees.
  - The server cannot tell a person from an agent holding the same key. Maintainer keys must stay out of agent settings.
  - Someone who works in two teams needs two keys.
  - Each request costs one more indexed lookup.

## Alternatives Considered

- **Teams private by default, or able to opt out**: a private default stops the sharing the product is for. An opt-out can be added later if a team needs one.
- **Review company facts only**: unit and function facts also reach other teams' agents, and one rule is easier to remember.
- **Single sign-on**: agents need a fixed credential anyway. Sign-in could later issue these keys.
- **One server per team**: complete separation, but no sharing.
- **Keys in a settings file**: no migration, but adding or revoking one needs a restart.

## Not Addressed

- Finding secrets in facts before they are stored.
- Rate limits per key.

## References

- `requireAuth` and `ContextFromHeaders` in [`internal/api/server.go`](../../internal/api/server.go)
- [`internal/service/service.go`](../../internal/service/service.go)
- [`migrations/001_init.sql`](../../migrations/001_init.sql) (the fact status check)
