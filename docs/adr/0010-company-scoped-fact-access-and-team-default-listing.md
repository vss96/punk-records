# ADR-0010: Company-Scoped Fact Access and Team-Default Listing

- **Status**: Accepted (amends [ADR-0001](0001-matrix-org-hierarchy-and-scope-isolation.md))
- **Date**: 2026-12-13

## Context

[ADR-0001](0001-matrix-org-hierarchy-and-scope-isolation.md) makes the company the tenant boundary and a team's facts private to the team's path. Two operations broke that:

1. **Get and archive by ID ignored the company.** `GET /api/v1/facts/{id}`, `POST /api/v1/facts/{id}/archive`, and the `archive_fact` MCP tool took only a UUID, so anyone who knew a fact's ID could read or archive another company's fact.
2. **Listing without `scope_type` listed the whole company.** The service treated an empty `scope_type` as "every scope", sibling teams included. The MCP tool hid this by defaulting to `team` itself, but REST passed the empty value through, so the two transports disagreed.

## Decision

1. **Fact access by ID is company-scoped, in the store.** `store.Store.GetFact` and `ArchiveFact` take the company ID, and both adapters match on `id` *and* `company_id`, so an archive is one atomic `UPDATE ... WHERE id = $1 AND company_id = $2`. The service resolves only the caller's company for these calls (a stale team slug does not turn a valid read into an error).
2. **Another company's fact is `404 Not Found`**, the same error as a missing ID, so a caller cannot learn whether an ID exists elsewhere.
3. **The company is required.** REST takes it from the `company` query parameter, else `X-Punk-Company`; MCP from the `archive_fact` tool's `company` argument, else the session defaults. With none, the call is `400`.
4. **A listing covers exactly one scope.** An empty `scope_type` means the caller's team, applied in the service by the same rule `StoreFact` uses (`targetScope`); with no team in context it is `400`. `store.ListFilter.Scope` is a required `domain.Scope` value, so "every scope in the company" cannot be expressed.
5. **Both `mcpserver.Backend` implementations are checked at compile time** (`internal/mcpserver/backend_test.go`).

## Rationale & Trade-offs

- **Pros**:
  - The check lives where the data is read and written, so no caller can skip it, and both adapters are held to it by the shared store contract.
  - REST and MCP now give the same answer to the same listing request; the defaulting rule has one owner.
- **Cons / Trade-offs**:
  - **Breaking REST change.** Clients that called `GET /api/v1/facts/{id}` or `POST /api/v1/facts/{id}/archive` without a company now get `400`, and `GET /api/v1/facts` without `scope_type` and without a team now gets `400` instead of every fact in the company.
  - There is no longer a single call that lists every fact of a company; a caller lists each scope it can name.

## Alternatives Considered

- **`403 Forbidden` for another company's fact**: clearer to an honest caller, but confirms that the ID exists.
- **Check the company in the service after `GetFact`**: leaves a read-then-check window for archive and relies on every caller remembering the check.
- **Default listings to the caller's whole path** (team, unit, function, company): useful, but changes both transports and blurs "list a scope" with "search a cascade".

## Not Addressed

- Within a company, any caller can still get or archive any fact by ID, including a sibling team's. Restricting that to the caller's path is a separate decision about who may retire company-wide facts.
- `punkd` authenticates with one shared API key, so a key holder can name any company. This ADR prevents mistakes and guessed IDs crossing tenants; per-company credentials are needed for isolation against a malicious key holder.

## References

- [`internal/store/store.go`](../../internal/store/store.go), [`internal/store/storetest/storetest.go`](../../internal/store/storetest/storetest.go)
- [`internal/service/service.go`](../../internal/service/service.go) (`resolveCompany`, `targetScope`)
- [`internal/api/server.go`](../../internal/api/server.go), [`internal/api/client.go`](../../internal/api/client.go), [`internal/mcpserver/server.go`](../../internal/mcpserver/server.go)
