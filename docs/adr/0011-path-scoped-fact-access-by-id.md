# ADR-0011: Path-Scoped Fact Access by ID

- **Status**: Accepted (amends [ADR-0010](0010-company-scoped-fact-access-and-team-default-listing.md))
- **Date**: 2026-12-13

## Context

[ADR-0010](0010-company-scoped-fact-access-and-team-default-listing.md) confined get and archive by ID to the caller's company, and left one gap open: inside a company, any caller who knew a fact's ID could read, archive, or supersede it, including a sibling team's or another function's fact. Search and listing already stop at the caller's path ([ADR-0001](0001-matrix-org-hierarchy-and-scope-isolation.md)), so access by ID was the only way across. Superseding was the worst case: `supersedes_fact_id` marked the old fact superseded, retiring another team's knowledge without them seeing it.

## Decision

1. **Get, archive, and supersede by ID reach only facts on the caller's path**: the scopes of `ResolvedContext.Path()`, that is the caller's team, unit, and function when the context names them, and always the company.
2. **Any other fact is `404 Not Found`**, the same as a missing or foreign-company one, so a caller can't learn that an ID exists off its path.
3. **The check lives in the service** (`factOnPath`), on top of the store's company-scoped `GetFact` from ADR-0010. Checking then archiving is race-free because a fact's company and scope never change.
4. **The fact-by-ID routes take the full org context.** REST reads `company`, `team`, `unit`, and `function` query parameters, each falling back to its `X-Punk-*` header, the same way `GET /api/v1/facts` does. `archive_fact` takes the same overrides as the other MCP tools.
5. **The full caller context is resolved**, so an unknown team or function slug in the context is `404`, as it already is for store, search, and list.

## Rationale & Trade-offs

- **Pros**:
  - One rule for every way of reaching a fact: a caller sees and changes only what is on its path.
  - Closes the supersede hole, which no transport-level check could have caught.
- **Cons / Trade-offs**:
  - **Breaking change.** A caller that named only the company can now get or archive only company-wide facts. To act on a team fact it must name the team (or a context that includes it).
  - Any caller in a company can still archive or supersede company-wide facts, and anyone in a unit can retire that unit's facts. Finer rights (for example, only the author or an admin) would need a notion of roles that Punk Records doesn't have.
  - Get and archive now resolve the whole context, up to three extra lookups, instead of the company alone.

## Alternatives Considered

- **Pass the path to the store and filter in the query**: one round trip instead of two for archive, but widens `Store.GetFact`/`ArchiveFact` again for no correctness gain, since scope is immutable.
- **Restrict only archive and supersede, leave get open within the company**: reads would still leak sibling teams' facts to anyone holding an ID (IDs appear in search results, logs, and agent transcripts).

## References

- [`internal/service/service.go`](../../internal/service/service.go) (`factOnPath`, `GetFact`, `ArchiveFact`, `StoreFact`)
- [`internal/api/server.go`](../../internal/api/server.go) (`queryCaller`), [`internal/api/client.go`](../../internal/api/client.go) (`callerQuery`), [`internal/mcpserver/server.go`](../../internal/mcpserver/server.go)
