# ADR-0019: `embeddinggemma` as the Default Ollama Model

- **Status**: Accepted (amends [ADR-0004](0004-pluggable-embedding-providers.md))
- **Date**: 2026-12-25

## Context

The first run of the [retrieval test set](0018-retrieval-test-set.md) showed that the default Ollama model, `nomic-embed-text`, puts the right fact first for 68% of queries, and for only 33% when the answer is a unit, function, or company fact. It rates most unrelated texts at 0.5 or more, so the scope weights outweigh most real differences.

Better ranking and a better model could both fix this, so both were measured on the 79 queries that have an answer:

| Change | First | In top five |
| --- | --- | --- |
| None: `nomic-embed-text`, scope weights | 68% | 87% |
| `nomic-embed-text`, rank by similarity alone | 75% | 97% |
| `nomic-embed-text`, subtract 0.02 per scope level instead of multiplying | 77% | 96% |
| `nomic-embed-text`, fuse the ranks of each scope | 53% | 61% |
| `embeddinggemma`, scope weights as they are | **86%** | **99%** |

Ranking by similarity alone also puts a broader rule above the team's own in most of the cases where they disagree.

With 340 more invented facts in the team scopes, many of them near-identical error codes, `embeddinggemma` still did better: 86% and 99%, against 66% and 86%. Adding keyword matching did not improve its results there, and equal-weight rank fusion of the two made them worse (71% and 87%).

## Decision

1. **`embeddinggemma` is the default** when `EMBEDDING_PROVIDER=ollama` names no model, and in the Compose `ollama` profile.
2. **The scope weights stay.** With this model no other scope weights tried did better overall.
3. **Nothing is migrated.** To keep facts stored under the old default searchable, set `EMBEDDING_MODEL=nomic-embed-text` (`OLLAMA_EMBED_MODEL` with Compose).

## Rationale & Trade-offs

- **Pros**:
  - The largest gain found, from a one-line default. On CPU it is as fast as `nomic-embed-text` ([figures](../embeddings.md#ollama-performance-on-cpu)), and its vectors have the same 768 dimensions.
- **Cons / Trade-offs**:
  - **An existing deployment that relied on the default stops finding its facts** until it names the old model. v0.1.0 shipped with the old default, so the v0.2.0 upgrade notes say so.
  - At the `0.92` threshold it recognizes fewer reworded duplicates: 21% of the test pairs, against 57%. Its scores need their own threshold, which is a separate decision.
  - The download is 621 MB instead of 274 MB.
  - It is under the Gemma Terms of Use, which restrict some uses, not an open source license. Punk Records does not ship the model; whoever pulls it accepts the terms. `nomic-embed-text` (Apache 2.0) is one setting away.
  - It needs Ollama 0.11.10 or newer.
  - The test set is small and invented. The gap is large enough to act on, not to quote as a general result.

## Alternatives Considered

- **Change the scope weights instead**: helps `nomic-embed-text`, but the best values differ by model, and every setting traded broader answers against team overrides.
- **`mxbai-embed-large`**: 70% first, and about twice as slow.
- **Keyword matching, or a reranking model**: more code or a second model to run, for at most the 1% of answers now missing from the top five. Worth another look if real queries show misses.

## References

- [`internal/embedder/ollama.go`](../../internal/embedder/ollama.go), [`docker-compose.yml`](../../docker-compose.yml)
- The model was the BF16 GGUF Docker publishes as `ai/embeddinggemma:bf16`, with its two missing dense layers added, on Ollama 0.40.25. Without those layers it does slightly worse.
