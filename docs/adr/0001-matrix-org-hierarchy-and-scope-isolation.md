# ADR-0001: Matrix Org Hierarchy and Scope Isolation

- **Status**: Accepted
- **Date**: 2026-12-12

## Context

Agent sessions discover facts that belong at different organizational levels: some apply only to a single `team`, some to a `unit` (a group of teams), some to a cross-cutting `function` (e.g., `engineering`, `product`, `ops`), and some to the entire `company`.

A naive 4-level linear tree (`team → unit → function → company`) does not fit real organizations where a `unit` (such as `payments`) contains engineers, product managers, and ops specialists simultaneously. Conversely, storing loose string tags for org scopes makes tenant boundaries and parent-unit resolution fragile.

## Decision

Model organizational structure as a **matrix hierarchy**:
1. **Structural tree**: `company → unit → team` (every `team` belongs to exactly one `unit` in the same `company`).
2. **Cross-cutting axis**: `function` is scoped directly to `company`, cutting across units.
3. **Strict single-scope facts**: Each fact has one `scope_type` (`team`, `unit`, `function`, or `company`) and populates only the matching foreign key column, enforced by the PostgreSQL `chk_fact_scope_columns` `CHECK` constraint and mirrored validation in `memory.Store`.
4. **Composite tenant isolation**: `teams`, `units`, `functions`, and `facts` enforce `(company_id, <entity>_id)` composite foreign keys so cross-company references cannot exist.
5. **Automatic `team → unit` resolution**: In `service.Service.ResolveContext`, providing `TeamSlug` automatically resolves the parent `UnitID`/`UnitSlug`; passing a conflicting `UnitSlug` returns `domain.ErrInvalidInput`.

## Rationale & Trade-offs

- **Pros**:
  - Prevents sibling-team or cross-unit fact leakage while allowing shared `function` standards (e.g., engineering conventions) to reach all engineering teams across units.
  - Agents only need to know `company`, `team`, and optionally `function` — they do not have to repeat `unit` on every call.
  - Composite FKs eliminate multi-tenant ID spoofing at the database layer.
- **Cons / Trade-offs**:
  - Moving a `team` to a different `unit` changes which `unit` facts that team inherits dynamically (intended, since `team` facts stay scoped to `team_id`).
  - Org entities (`companies`, `units`, `teams`, `functions`) must be registered before storing facts referencing them.

## Alternatives Considered

- **Strict 4-level tree (`team → unit → function → company`)**: Rejected because a unit typically spans multiple functions, forcing artificial duplication of units per function.
- **Free-form string labels (`scope="team:checkout"`)**: Rejected due to lack of referential integrity, impossible automatic `team → unit` resolution, and risk of typo-induced silent misses.

## References

- [`internal/domain/org.go`](../../internal/domain/org.go)
- [`migrations/001_init.sql`](../../migrations/001_init.sql)
- [`internal/service/service.go`](../../internal/service/service.go) (`ResolveContext`)
- [`internal/store/memory/memory.go`](../../internal/store/memory/memory.go) (`validateFactRefsLocked`)
