# ADR-0018: Retrieval Test Set

- **Status**: Accepted
- **Date**: 2026-12-25

## Context

The scope weights, the `0.20` similarity floor, the `0.92` duplicate threshold, and the `0.95` unverified weight were chosen by judgment. [ADR-0017](0017-fact-sources-and-verification.md) says its weight should be revisited once there is a relevance test set, and [ADR-0013](0013-ollama-task-prompts-and-prompted-model-labels.md) could not measure its gain for lack of one. The other tests check that ranking follows the rules, not that the rules find the right fact.

## Decision

1. **A fixed test set** in [`internal/eval/data/`](../../internal/eval/data/): 125 facts of an invented company across every scope, 89 queries that each name the one fact they should find, and 42 pairs of similar facts. Queries are grouped by what they test: other words, exact identifiers, answers in a broader scope, team rules that override a broader one, outdated facts next to verified ones, and questions no fact answers.
2. **`make eval`** runs [`cmd/punk-eval`](../../cmd/punk-eval/main.go), which stores the facts in memory through `Service`, searches as an agent would, and prints how often the right fact comes first or in the top five. It repeats this for other weights and floors, and reports which pairs each duplicate threshold would match, by similarity alone. (`Service` only looks for duplicates among facts at `0.90` or more, so a lower threshold needs that limit lowered too.) It uses `punkd`'s `EMBEDDING_*` variables, so any supported model can be scored. It is a development tool and is not released.
3. **No quality gate in CI.** CI checks that the set is valid (each wanted fact exists and its caller can see it) and that the scorer works, with `localhash`. `localhash` only matches words, so its scores say nothing about a real model.
4. **Production values stay as they are here.** Changing one is its own decision, made with these numbers.

## First Results

Measured on 2026-12-25 with Ollama 0.40.25. The models were the GGUF files Docker publishes as `ai/nomic-embed-text-v1.5` (F16), `ai/embeddinggemma` (BF16), and `ai/mxbai-embed-large` (F16), which may differ slightly from the ones `ollama pull` fetches. Docker's `embeddinggemma` file lacks the model's two final dense layers, so they were added from the published weights. The result matches the reference model's vectors, and the size of Ollama's own download.

Share of queries whose fact came first, with production settings:

| Queries | `nomic-embed-text` | `embeddinggemma` | `mxbai-embed-large` |
| --- | --- | --- | --- |
| Other words (22) | 73% | 77% | 68% |
| Exact identifiers (22) | 95% | 95% | 91% |
| Answer in a broader scope (21) | 33% | 100% | 57% |
| Team rule overrides a broader one (10) | 80% | 80% | 80% |
| Outdated next to verified (4) | 50% | 25% | 0% |
| All (79) | 68% | 86% | 70% |

- **The scope weights bury broader facts with `nomic-embed-text`.** Without them, broader answers come first for 90% of queries instead of 33%, but team overrides fall from 80% to 20%. Weights of 1 / 0.95 / 0.92 / 0.88 give 67% and 60%. `nomic-embed-text` rates most unrelated texts at 0.5 or more, so a 0.78 weight outweighs most real differences. With `embeddinggemma` broader answers come first for all 21 queries, and no other scope weights tried did better overall. [ADR-0019](0019-embeddinggemma-as-default-ollama-model.md) makes it the default for that reason.
- **The unverified weight rarely decides between an outdated fact and its verified replacement.** At `0.95` the replacement comes first for 0 to 2 of 4 queries; at `0.90` for 2 to 4, at the cost of other queries. Superseding the old fact is still the reliable fix.
- **What the similarity floor does depends on the model.** At `0.20`, all ten questions without an answer still return facts with `nomic-embed-text`, and four of ten with `embeddinggemma`. Silencing all ten takes 0.60 with the former. For the latter, 0.30 silences nine, and drops the right fact from the top five for 2% of the other queries.
- **No duplicate threshold separates a rewording from a correction.** At `0.92`, `nomic-embed-text` matches 57% of reworded duplicates and 71% of facts whose value changed ("max 20 connections" and "max 40"). `embeddinggemma` matches 21% and 64%, so it stores more reworded duplicates. With `dedup_mode: skip` such a correction is dropped and the outdated fact kept. The default, `allow`, stores both.
- **Exact identifiers are already found**, first for 91% to 95% of queries and in the top five for all of them. This set shows little room for keyword search to help.

## Rationale & Trade-offs

- **Pros**:
  - A change to ranking or to the model can be compared before and after, in seconds, on the same set.
  - The queries go through the real service, so a bug in scope resolution or weighting shows too.
- **Cons / Trade-offs**:
  - **The set is small and invented.** One query is 1.3 points of the total, and 10 points of a group of ten. Small differences mean nothing.
  - **The overall share depends on the mix of queries**, which is a guess. Compare the groups, not only the total.
  - The author of the queries also wrote the facts, so wording may overlap more than in real use. Queries from real sessions would be better, and can replace these.
  - Each scope holds at most a few dozen facts. A scope with thousands is harder, above all for exact identifiers, so the last result may not hold there.
  - Only the in-memory store is scored. The PostgreSQL store passes the same contract, but its HNSW path is approximate in large scopes.
  - Tuning values to fit this set would hide its gaps. Prefer a change that helps with more than one model.

## Alternatives Considered

- **A public benchmark** such as LoCoMo or LongMemEval: tests recall of conversations, not of short facts in an org's scopes, so it says nothing about the scope weights.
- **Run a real model in CI**: catches a regression without anyone thinking of it, but every run would download a model, and a threshold on a set this small would fail by chance or be too loose to matter.
- **A `punk` subcommand**: would let operators score their own facts, but needs a format for their queries. It can come later.
- **Graded relevance (nDCG)**: finer, but needs several judged facts per query. One right answer is easier to agree on.

## References

- [`internal/eval/eval.go`](../../internal/eval/eval.go), [`internal/eval/report.go`](../../internal/eval/report.go), [Testing](../testing.md#scoring-search-quality)
