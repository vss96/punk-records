# Embedding providers

`punkd` turns every fact and query into a vector with the provider you choose. `localhash` needs nothing but only matches shared words, so use it for tests and demos. For real use, pick a hosted provider, or Ollama to keep everything on your own machines.

| Provider | `EMBEDDING_PROVIDER` | Required Env Vars | Default Model & Dim |
| --- | --- | --- | --- |
| Local Hash (dev/test only) | `localhash` | none | `localhash-v1-256` (256) |
| OpenAI | `openai` | `OPENAI_API_KEY` | `text-embedding-3-small` (1536) |
| Google Gemini | `gemini` | `GEMINI_API_KEY` | `gemini-embedding-001` (768) |
| Ollama (local) | `ollama` | `OLLAMA_URL` (default `http://localhost:11434`) | `embeddinggemma` (768) |

Override defaults with `EMBEDDING_MODEL` and `EMBEDDING_DIMENSIONS`. See [Configuration](run-punkd.md#configuration) for every variable.

> **Choose before you store much.** Searches only match facts embedded with the same model and dimension, so changing either hides older facts until you run [`punk reembed`](cli.md#reembed).

## Which Ollama model

The default is `embeddinggemma`, which found the right fact more often than the others on the project's [retrieval test set](testing.md#scoring-search-quality), at the same speed as `nomic-embed-text`. It is under the Gemma Terms of Use. For an Apache 2.0 model, set `EMBEDDING_MODEL=nomic-embed-text`, or `OLLAMA_EMBED_MODEL` with Docker Compose.

**Already storing facts with `nomic-embed-text`, the default in v0.1.0?** Set it explicitly in the same way, or switch to the new default and run [`punk reembed`](cli.md#reembed). Otherwise searches stop finding them.

## Ollama task prompts

With Ollama, models trained with retrieval prompts (`nomic-embed-text`, `nomic-embed-text-v2-moe`, `embeddinggemma`, `qwen3-embedding`, `mxbai-embed-large`, `snowflake-arctic-embed`, `snowflake-arctic-embed2`) get their query and document prompts added, and their facts are stored under the model name plus `+prompts-v1` (for example `embeddinggemma+prompts-v1`).

**Upgrading from an earlier release with facts already stored under one of those models without prompts?** Set `OLLAMA_TASK_PROMPTS=false` to keep them searchable and deduplicated, or run [`punk reembed`](cli.md#reembed).

## Ollama performance on CPU

Measured with Ollama 0.40.22 on a 4 vCPU Xeon @ 2.1 GHz with 15 GB RAM and no GPU. Each text was sent as its own `/api/embed` request, which is how `punkd` calls Ollama. Latencies are median / p95 in milliseconds.

| Model | Size | Dim | Cold load | Query (~5 tokens) | Fact (~60 tokens) | Long (~480 tokens) | Throughput |
| --- | --- | --- | --- | --- | --- | --- | --- |
| `all-minilm` | 45 MB | 384 | 0.27 s | 7 / 11 | 13 / 17 | 35 / 39 | ~75 texts/s |
| `snowflake-arctic-embed:s` | 67 MB | 384 | 0.27 s | 9 / 12 | 20 / 23 | 138 / 153 | ~42 texts/s |
| `nomic-embed-text` | 274 MB | 768 | 0.54 s | 27 / 37 | 88 / 98 | 615 / 634 | ~10 texts/s |
| `embeddinggemma` (default) | 621 MB | 768 | 1.07 s | 27 / 35 | 85 / 93 | 596 / 613 | ~10 texts/s |
| `qwen3-embedding:0.6b` | 639 MB | 1024 | 1.33 s | 28 / 38 | 103 / 112 | 836 / 881 | ~9 texts/s |
| `mxbai-embed-large` | 669 MB | 1024 | 0.85 s | 62 / 73 | 202 / 237 | 1356 / 1483 | ~4.7 texts/s |
| `bge-m3` | 1.2 GB | 1024 | 2.11 s | 62 / 78 | 239 / 263 | 1567 / 1661 | ~4.5 texts/s |

- **End to end:** `punkd` (in-memory store, `nomic-embed-text`, which is as fast as the default) took 65–80 ms to store a fact and 30–43 ms to search.
- **Cold load:** the first request after Ollama unloads an idle model (5 minutes by default) adds the cold-load time. Set `OLLAMA_KEEP_ALIVE` on the Ollama server to keep the model loaded.
- **Bulk imports:** this is the slow case on CPU. 10,000 facts take about 17 minutes with `embeddinggemma` or `nomic-embed-text`, and about 2 minutes with `all-minilm`.
- **Batching:** on CPU, sending 64 texts in one request was no faster than 4 concurrent single-text callers.
- **Other hardware:** machines with a GPU or Apple Silicon should be faster. These numbers were measured on CPU only.
- **Licenses:** Ollama models are free to pull and run locally, but each keeps its own license. `embeddinggemma` is under the Gemma Terms of Use; the others listed are Apache 2.0 or MIT.
