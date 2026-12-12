# ADR-0004: Pluggable Stdlib HTTP Embedding Providers

- **Status**: Accepted
- **Date**: 2026-12-12

## Context

Teams adopting Punk Records run in diverse environments: some use OpenAI or Gemini APIs, some run local models with Ollama, and local development/CI needs zero-API-key deterministic embeddings. Pulling heavy vendor SDKs for every provider increases binary size, dependency churn, and version conflicts.

## Decision

1. **Minimal `Provider` interface**: Define `embedder.Provider` (`Name()`, `Model()`, `Dimensions()`, `Embed(ctx, text, taskType)`) in `internal/embedder/embedder.go`.
2. **Task-type asymmetry**: Pass `TaskDocument` when indexing facts (`summary + "\n" + content`) and `TaskQuery` when embedding search queries, allowing asymmetric providers such as Gemini (`RETRIEVAL_DOCUMENT` vs `RETRIEVAL_QUERY`) to optimize retrieval quality.
3. **Zero-SDK stdlib `net/http` clients**: Implement `openai`, `gemini`, and `ollama` directly on `net/http` + `encoding/json`, plus `localhash` (signed FNV-1a projections over word unigrams and character 3-grams, unit-normalized, 256-dim default) for offline tests and quick local runs.
4. **Strict vector validation**: Enforce `ValidateVector` on every returned vector to reject empty slices, dimension mismatches, `NaN`/`Inf`, and zero-L2-norm vectors (since `pgvector` cosine distance returns `NaN` on zero vectors).

## Rationale & Trade-offs

- **Pros**:
  - Minimal dependency graph and fast builds.
  - All HTTP providers are easily testable in-process via `http.RoundTripper` mocks without opening loopback TCP sockets.
  - Zero-API-key onboarding via `EMBEDDING_PROVIDER=localhash` while keeping production quality one env var away (`openai`, `gemini`, `ollama`).
- **Cons / Trade-offs**:
  - `localhash` captures lexical overlap rather than deep semantic synonyms and must not be confused with neural embeddings in production.
  - Switching providers or dimensions requires storing/querying under the new `(embedding_model, embedding_dim)` pair.

## Alternatives Considered

- **Official OpenAI / Google GenAI Go SDKs**: Rejected for embedding-only calls because each SDK brings large transitive dependency trees for a single HTTP POST endpoint.
- **CGO / ONNX runtime embedded in `punkd`**: Rejected to keep `CGO_ENABLED=0` static builds and simple container images (`Dockerfile`).

## References

- [`internal/embedder/embedder.go`](../../internal/embedder/embedder.go)
- [`internal/embedder/openai.go`](../../internal/embedder/openai.go)
- [`internal/embedder/gemini.go`](../../internal/embedder/gemini.go)
- [`internal/embedder/ollama.go`](../../internal/embedder/ollama.go)
- [`internal/embedder/localhash.go`](../../internal/embedder/localhash.go)
