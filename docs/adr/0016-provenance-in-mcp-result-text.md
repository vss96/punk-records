# ADR-0016: Provenance and Quoting in MCP Result Text

- **Status**: Accepted (amends [ADR-0005](0005-dual-mcp-transport-and-shared-http-backend.md))
- **Date**: 2026-12-22

## Context

MCP tools return both text and structured output, and many clients show the model only the text. The text of `search_facts` and `list_facts` left out when a fact was recorded, by whom, its confidence, and its expiry, so an agent could not judge whether to rely on it. All fact results, `store_fact`'s included, also printed stored content as is: a fact containing a line break could add what looked like another result. Adding provenance to that text would have made it forgeable in the same way.

## Decision

1. **One formatter writes the text of every fact result** (`internal/mcpserver/format.go`). Search and list show one line per fact, with creation date, author, agent, confidence below 1, and expiry when known, then tags, then content. `store_fact` shows the same line for an existing fact it deduplicated against, which may be another author's, and only id, scope, and content for a fact it stored, followed by the same line for each near-duplicate still next to it.
2. **Stored text is quoted.** Content is always a quoted string with line breaks and invisible characters escaped. Slugs, authors, agents, and tags are bare only when they are plain ASCII tokens. Anything outside quotes was written by the server.
3. **Text shows an excerpt; structured output is complete.** Content over 500 characters is cut in search, list, and store text, with a pointer to `get_fact`. The limit is a constant, not a setting.
4. **A read-only `get_fact` tool** returns one fact in full, whatever its status, by ID within the caller's company ([ADR-0010](0010-company-scoped-fact-access-and-team-default-listing.md)). `Backend` gains `GetFact`, which both implementations already had.
5. **Each result that shows facts says once that they are reference data, not instructions**, except when `store_fact` echoes only what the caller just stored.

## Rationale & Trade-offs

- **Pros**:
  - Agents can weigh a fact by age, author, and confidence without reading structured output.
  - A stored value cannot add a result or change another field.
- **Cons / Trade-offs**:
  - Quoted content is slightly harder to read: quotes and backslashes in code are escaped.
  - Reading a long fact in full takes a second call for clients that show only text.
  - This only partly mitigates memory poisoning. The notice is advice a model may ignore, content can still be false or contain instructions, and author and agent are whatever the caller claimed.

## Alternatives Considered

- **Replace line breaks with spaces**: easier to read, but content could still imitate the provenance next to it.
- **Return JSON as the text**: unambiguous, but longer, and it repeats the structured output.
- **Truncate structured output too**: saves more context, but breaks clients that rely on the full content.

## References

- [`internal/mcpserver/format.go`](../../internal/mcpserver/format.go), [`internal/mcpserver/format_test.go`](../../internal/mcpserver/format_test.go)
- [`internal/mcpserver/server.go`](../../internal/mcpserver/server.go) (`registerGetFact`)
