# ADR-0023: Batch Stores and Re-embedding

- **Status**: Accepted (amends [ADR-0004](0004-pluggable-embedding-providers.md))
- **Date**: 2026-12-25

## Context

`punk import` sent one fact per request and waited for its embedding, so with a hosted provider it spent nearly all its time waiting on the network. Changing the embedding model hid every stored fact from searches, since vectors of different models can't be compared, and the only way back was export and import, which gives facts new IDs and drops their history and verifications.

## Decision

1. **`POST /api/v1/facts/batch`** stores up to 100 facts. A hosted provider gets 8 of them at a time to embed and Ollama one, then they are stored one by one in order, so a fact is still compared with the ones before it in the same file. The batch ends at the first fact that fails; the ones before it stay stored, as `punk import` always worked. The response names what was stored and what failed.
2. **`POST /api/v1/reembed`** embeds a batch of a company's facts again with the current model, and says how many are left. `punk reembed` repeats it until none are. Only the embedding changes: IDs, dates, history, and verifications stay. It covers active and proposed facts, since no search returns the others, and needs an admin key.
3. **A rate-limited (`429`) embedding request of a batch is retried** up to three times, because eight requests at once reach a provider's limit sooner. A search or a single store still fails at once, since someone is waiting for it.

Importing 320 facts into PostgreSQL, against a stand-in for the provider with a fixed response time:

| Provider | One at a time | Batches |
| --- | --- | --- |
| OpenAI, 150 ms per request, any number at once | 63.9 s | 9.2 s |
| Ollama, 85 ms per request, one at a time | 43.1 s | 42.4 s |

Ollama gets one text at a time because on a CPU it answers one at a time. With 8 open requests and a slow model, the last ones waited longer than the 30-second timeout of a request, and the batch failed. For the same reason the CLI sends only 8 facts per request: a batch that times out keeps nothing, so with more of them a slow model could fail at the same place every time.

## Rationale & Trade-offs

- **Pros**: The order of the file, duplicate detection, and access checks are the same as for single stores.
- **Cons / Trade-offs**:
  - While a re-embedding runs, searches find only the facts already done.
  - A fact that the provider always refuses stops `punk reembed` at that fact. `punkd`'s log names it, and archiving it lets the rest continue.
  - Ollama on a GPU could take more than one text at once, but `punkd` can't tell. Another slow server behind `OPENAI_BASE_URL` gets 8, and can time out if it answers one at a time.
  - If a batch request itself times out, the client doesn't know which of its facts were stored. Importing the file again skips them, unless it uses `--dedup allow`.
  - A batch answers `200` even if a fact in it failed, so clients must read `failed`.

## Alternatives Considered

- **Several single stores at once, from the client**: No new endpoint, but two similar facts in one file could both be stored, because neither sees the other.
- **The providers' own batch requests**: Fewer requests, but a different format for each provider. It can be added behind the same endpoint.
- **Re-embedding when `punkd` starts**: Would call a paid provider without being asked, and hold up startup.

## References

- [`internal/service/bulk.go`](../../internal/service/bulk.go), [`internal/api/bulk.go`](../../internal/api/bulk.go), [`internal/cli/reembed.go`](../../internal/cli/reembed.go)
