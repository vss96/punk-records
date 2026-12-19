# ADR-0013: Ollama Task Prompts and Prompted Model Labels

- **Status**: Accepted (amends [ADR-0004](0004-pluggable-embedding-providers.md))
- **Date**: 2026-12-19

## Context

[ADR-0004](0004-pluggable-embedding-providers.md) passes a `TaskType` to every embedder, `TaskDocument` when storing a fact and `TaskQuery` when searching, so asymmetric retrieval models can embed the two differently. Gemini uses it (`RETRIEVAL_DOCUMENT` / `RETRIEVAL_QUERY`). The Ollama embedder ignored it.

Ollama's `/api/embed` sends its `input` to the model unchanged, and several of the models Ollama serves for retrieval were trained with a fixed prompt in front of the text. The model cards say to use it. Without it, the model sees input unlike what it was trained on, and retrieval quality drops. The default Ollama model, `nomic-embed-text`, is one of them: its model card says the `search_query: ` and `search_document: ` prefixes are required.

Adding prompts changes the vectors a model produces. The store only compares embeddings with the same `embedding_model` and `embedding_dim`, so a deployment that has stored facts would otherwise compare new prompted queries with old unprompted documents, and dedup would compare new prompted documents with old unprompted ones. Both comparisons are skewed.

## Decision

1. **The Ollama embedder adds each model's documented prompts.** `ollamaTaskPrompts` in [`internal/embedder/ollama.go`](../../internal/embedder/ollama.go) maps a model's base name (namespace, `:tag` and `@digest` stripped, lower-cased) to its query and document prefixes:

   | Model | Query prefix | Document prefix |
   | --- | --- | --- |
   | `nomic-embed-text`, `nomic-embed-text-v2-moe` | `search_query: ` | `search_document: ` |
   | `embeddinggemma` | `task: search result \| query: ` | `title: none \| text: ` |
   | `qwen3-embedding` | `Instruct: Given a web search query, retrieve relevant passages that answer the query\nQuery:` | none |
   | `mxbai-embed-large` | `Represent this sentence for searching relevant passages: ` | none |
   | `snowflake-arctic-embed` | `Represent this sentence for searching relevant passages: ` | none |
   | `snowflake-arctic-embed2` | `query: ` | none |

   Models not in the table, such as `all-minilm` and `bge-m3`, need no prompt and are embedded unchanged. So are Hugging Face GGUF references (`hf.co/<org>/<repo>`): their names vary too much to match reliably, even when the underlying model needs prompts.
2. **Prompted embeddings get their own model label.** For a model in the table, `Embedder.Model()`, and so each fact's stored `embedding_model`, is the configured model name plus `+prompts-v1` (for example `nomic-embed-text+prompts-v1`). Ollama is still asked for the configured model. Prompted and unprompted vectors therefore never meet in a search or a dedup check. Any later change to a prompt must change the suffix too.
3. **`OLLAMA_TASK_PROMPTS=false` turns this off** (default `true`). Like the other provider settings, it is read only when `EMBEDDING_PROVIDER=ollama`. Text goes to Ollama unchanged and the label is the bare model name, exactly as before, so a deployment with facts already stored keeps finding them.

## Rationale & Trade-offs

- **Pros**:
  - Ollama models get the input they were trained on, which their model cards say retrieval quality depends on. The default Ollama setup benefits without any configuration.
  - The label keeps the invariant the store already relies on: two vectors are compared only if they were made the same way.
- **Cons / Trade-offs**:
  - **Upgrading hides existing facts.** A deployment that already stored facts with a listed model stops finding them in searches, because they carry the bare label. The near-duplicate check misses them for the same reason, so storing one of them again creates a second active copy instead of being caught as a duplicate. Listings and `GET /api/v1/facts/{id}` still return the old facts. Set `OLLAMA_TASK_PROMPTS=false` to keep them searchable and deduplicated, or store them again and archive the old copies.
  - The table must track the model cards by hand. A model added to Ollama later gets no prompt until it is listed.
  - The near-duplicate thresholds (0.90 report, 0.92 dedup) were not re-tuned. Shared prompt text can raise document-to-document similarity a little.
  - The retrieval gain was not measured on this repository's data; it rests on the model cards.

## Alternatives Considered

- **Keep the bare model name as the label**: upgrades keep old facts visible, but mix prompted and unprompted vectors in every comparison, silently and with no way to tell them apart afterwards.
- **A user-supplied prompt per task (`OLLAMA_QUERY_PROMPT`, `OLLAMA_DOCUMENT_PROMPT`)**: flexible, but every user has to find the right prompts, and the label would have to encode arbitrary text to stay honest. It can still be added on top of the table.
- **Re-embed stored facts on upgrade**: the right long-term tool for any model change, but a larger feature than this fix. It is not addressed here.

## References

- [`internal/embedder/ollama.go`](../../internal/embedder/ollama.go), [`internal/embedder/embedder.go`](../../internal/embedder/embedder.go) (`Config.DisableOllamaTaskPrompts`)
- [`internal/config/config.go`](../../internal/config/config.go) (`OLLAMA_TASK_PROMPTS`)
- [`internal/embedder/embedder_test.go`](../../internal/embedder/embedder_test.go) (`TestOllamaTaskPrompts`)
