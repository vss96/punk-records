# ADR-0020: Ask Agents to Search Before Every Change, Not Only Larger Tasks

- **Status**: Accepted (amends [ADR-0005](0005-dual-mcp-transport-and-shared-http-backend.md))
- **Date**: 2026-12-25

## Context

A fact only helps an agent that looks it up. The MCP server instructions asked for a search "before starting a non-trivial task". The obvious next step was a `punk prime` command, run by a session-start hook, that loads a short brief of facts into every session, as several other memory tools do.

Both were tested with Claude Sonnet agents, on 7,000 invented facts that included the [retrieval test set](0018-retrieval-test-set.md). Each agent got the text a session would start with, one small repository, and one request that did not mention Punk Records. Except in the first row, the instructions sat among a repository guide and seven other servers' instructions.

| Requests | Old instructions | Old instructions and a `punk prime` brief | New instructions |
| --- | --- | --- | --- |
| Something to fill in, such as "set the maximum number of connections" | 8 of 8 | 8 of 8 | not run |
| The same, in the busier session | 8 of 8 | not run | not run |
| A small, complete request that breaks a recorded rule, such as "raise `MaxConns` to 50" | 6 of 8 | 8 of 8 | 8 of 8 |
| The two missed ones, twice more | 3 of 4 | not run | 4 of 4 |

An agent passed if it used the recorded value, or told the developer about the rule. In one of the three failures the agent never searched. In the other two it searched once, and facts about single services' logs hid the rule.

## Decision

1. **The instructions ask for a search before any change, "even a single value"**, and say why: the request itself may go against a recorded decision.
2. **They ask for a second search in other words** when the first finds nothing that fits.
3. **`punk prime` is not added.** It did no better here than the new sentences, and it needs a command, a hook in every developer's settings, and up to 1,000 tokens in every session.

## Rationale & Trade-offs

- **Pros**:
  - Nothing to install or configure: every client that shows server instructions gets it when `punkd` or `punk-mcp` is upgraded.
- **Cons / Trade-offs**:
  - Agents search more, including for changes no fact is about. A search took one call and well under a second here.
  - **The evidence is thin**: 12 of 12 against 9 of 12 could be chance. The change is cheap enough to make anyway.
  - One model was tested, in short sessions, with the tools run from a shell instead of over MCP. The instructions may be forgotten in a long session or after compaction, and some clients don't show them at all. A session-start brief could still help there, and should be tested there before it is built.

## Alternatives Considered

- **`punk prime` as well**: revisit with evidence from long sessions, or from clients that hide server instructions. Those can use the snippet in [Using the tools well](../guide.md#suggested-agent-instructions).
- **A hook that searches with each prompt**: one search is not reliable enough. In a store this size, the right fact was in the top five for 41 of 53 questions.

## References

- `ServerInstructions` in [`internal/mcpserver/server.go`](../../internal/mcpserver/server.go)
