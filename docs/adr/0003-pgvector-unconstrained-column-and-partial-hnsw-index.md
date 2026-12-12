# ADR-0003: Unconstrained `pgvector` Column and Partial Expression HNSW Index

- **Status**: Accepted
- **Date**: 2026-12-12

## Context

Punk Records supports pluggable embedding providers with different output dimensions (`localhash`: 256, `gemini-embedding-001` / `nomic-embed-text`: 768, `text-embedding-3-small`: 1536, `text-embedding-3-large`: 3072). Hardcoding `vector(1536)` in `migrations/001_init.sql` would prevent switching providers or using `localhash` in tests without altering the schema.

In addition, two `pgvector` + `pgx` technical constraints apply:
1. `pgvector` cannot build an HNSW index directly on an unconstrained `vector` column, and `vector` HNSW indexes support up to 2000 dimensions.
2. Calling `pgxvec.RegisterTypes` in `pgxpool` `AfterConnect` fails if the `vector` extension has not yet been created in the database.

## Decision

1. **Unconstrained column + model metadata**: Define `facts.embedding` as `vector NOT NULL` alongside `embedding_model TEXT NOT NULL` and `embedding_dim INT NOT NULL`, and filter all vector queries by `embedding_model` and `embedding_dim`.
2. **Dynamic partial expression HNSW index**: On startup in `postgres.New` (`EnsureVectorIndex`), if `1 <= embeddingDim <= 2000`, run:
   ```sql
   CREATE INDEX IF NOT EXISTS idx_facts_embedding_hnsw_<dim>
   ON facts USING hnsw ((embedding::vector(<dim>)) vector_cosine_ops)
   WHERE embedding_dim = <dim> AND status = 'active'
   ```
   and cast both column and query parameter to `::vector(<dim>)` inside `FindSimilarInScope` and `SearchCascade`.
3. **Two-phase bootstrap connection**: Run embedded SQL migrations (`CREATE EXTENSION IF NOT EXISTS vector`) on a plain `pgx.Connect` before constructing the `pgxpool.Pool` whose `AfterConnect` calls `pgxvec.RegisterTypes`.

## Rationale & Trade-offs

- **Pros**:
  - Works seamlessly across `localhash` (256), Ollama (768), Gemini (768), and OpenAI (1536) using one static schema migration.
  - Partial expression index only indexes `active` rows of the matching dimension, keeping HNSW memory small and query plans fast.
  - Prevents mixed-model cosine comparison bugs by always scoping queries to `(embedding_model, embedding_dim)`.
- **Cons / Trade-offs**:
  - If `embeddingDim > 2000` (e.g., un-truncated 3072-dim `text-embedding-3-large`), `EnsureVectorIndex` skips HNSW creation and PostgreSQL falls back to exact sequential cosine scan (can be addressed later via `halfvec` casting if needed).
  - Switching embedding models requires re-embedding existing facts or running with a dual-read strategy if old facts should remain searchable.

## Alternatives Considered

- **Fixed `vector(1536)` column**: Rejected because it breaks `localhash`, Gemini (768), and Ollama (768) out of the box unless vectors are artificially zero-padded.
- **Single connection pool without bootstrap**: Rejected because `AfterConnect` fails on a fresh database before `001_init.sql` creates the `vector` extension.

## References

- [`migrations/001_init.sql`](../../migrations/001_init.sql)
- [`internal/store/postgres/migrate.go`](../../internal/store/postgres/migrate.go)
- [`internal/store/postgres/postgres.go`](../../internal/store/postgres/postgres.go) (`New`, `EnsureVectorIndex`, `SearchCascade`)
