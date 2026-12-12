# ADR-0008: Typed Domain Values: Parse at the Edge, Trust Inside

- **Status**: Accepted (amends [ADR-0004](0004-pluggable-embedding-providers.md))
- **Date**: 2026-12-12

## Context

A fact's scope was four loose fields (`ScopeType`, `TeamID`, `UnitID`, `FunctionID`) that had to agree with each other. The single-scope rule ([ADR-0001](0001-matrix-org-hierarchy-and-scope-isolation.md)) was enforced by the database CHECK constraint, re-checked in the memory store, and re-derived in every place that mapped a scope type to its column: the service's cascade builder, the Postgres list and search queries, and the MCP DTO mapping.

Embedding vectors were `[]float32` passed alongside a model name and dimension. Each provider called `embedder.ValidateVector` itself, so a provider that forgot to would let a zero or `NaN` vector reach `pgvector`.

Request values had the same problem. Confidence, TTL, dedup mode, similarity floor, and weights were checked ad hoc in the service, and some cases slipped through: a `NaN` confidence passed the `> 1` check, and a very large `ttl_hours` overflowed into an expiry in the past.

## Decision

1. **`domain.Scope`** is a value with unexported fields, built only by `TeamScope`, `UnitScope`, `FunctionScope`, `CompanyScope`, or `ScopeFromColumns` (which enforces the single-scope rule). `Scope.Columns()` is the one mapping from a scope to the database's nullable columns. `Scope` is comparable, so stores match scopes with `==`.
2. **`domain.Embedding`** is a value built only by `NewEmbedding(model, vector, wantDim)`, which rejects an empty model, an empty or wrong-sized vector, `NaN`/`Inf`, and a zero norm, and copies the input. `embedder.Embed(ctx, provider, text, task)` is the only way the service gets one, so every provider's output is validated in one place. `Embedding.Comparable` and `CosineSimilarity` carry the model-and-dimension isolation rule.
3. **Read and write models are separate.** `domain.NewFact` is what a store inserts (it carries the `Embedding`); `domain.Fact` is what a store returns (it carries the `Scope` and no vector). `Fact` keeps its flat JSON wire format through a custom `MarshalJSON`/`UnmarshalJSON`, and decoding rejects a scope whose columns disagree.
4. **Raw input is parsed once.** `service/request.go` turns `StoreFactInput` and `SearchFactsInput` into validated request structs before any lookup, using `ParseScopeType`, `ParseConfidence`, `ParseDedupMode`, and `ScopeWeights.Validate`. `ResolvedContext` holds `OrgRef`s and produces scopes through `Scope(type)` and `Path()`.
5. **Store queries take typed values.** `store.ListFilter`, `SimilarScopeQuery`, and `CascadeSearchQuery` take `domain.Scope` and `domain.Embedding` instead of type-plus-ID pairs and raw vectors.

## Rationale & Trade-offs

- **Pros**:
  - An invalid scope or vector can't be built, so stores and the service no longer re-check them. The scope-to-column mapping lives in one function.
  - Validation bugs are fixed at the root: `NaN` confidence and TTL overflow are now rejected, and `min_similarity` and weights are range-checked.
  - The types are small and pure, so their invariants are tested directly with property tests ([ADR-0009](0009-layered-testing-with-property-based-tests.md)).
- **Cons / Trade-offs**:
  - `Fact` needs hand-written JSON methods to keep the flat wire shape.
  - Adapters convert at their edges (`Scope.Columns()` on write, `ScopeFromColumns` on read).

## Alternatives Considered

- **Keep loose fields and add a `Validate()` method**: callers can forget to call it, which is the bug class this removes.
- **Change the wire format to nest the scope**: cleaner JSON, but breaks every existing client and MCP schema for no behavioral gain.
- **Validate in each provider (ADR-0004's approach)**: replaced by validating once in `embedder.Embed`; providers now only fetch vectors.

## References

- [`internal/domain/scope.go`](../../internal/domain/scope.go), [`internal/domain/embedding.go`](../../internal/domain/embedding.go), [`internal/domain/fact.go`](../../internal/domain/fact.go)
- [`internal/service/request.go`](../../internal/service/request.go)
- [`internal/embedder/embedder.go`](../../internal/embedder/embedder.go) (`Embed`)
