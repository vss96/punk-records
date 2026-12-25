# Concepts

A **fact** is one self-contained piece of knowledge, such as "Checkout service requires pgxpool max 20 connections per pod". Agents store facts as they learn them, and later sessions find them by meaning. This page explains who sees which facts, and how they are ranked.

## Org hierarchy

A **company** contains **units**, and each **team** belongs to one unit. A **function** (engineering, product, ops) cuts across units. An agent always acts *as* someone in this hierarchy: its **caller context** names a company and usually a team and function.

```
acme (company)
 ├── payments (unit) ── checkout, refunds (teams)
 ├── growth (unit) ──── onboarding (team)
 └── engineering, product (functions, across every unit)
```

## Scopes

Every fact lives in exactly one scope: one team, one unit, one function, or the whole company. The scope decides whose searches return it by default:

| Stored in | Returned by default to |
| --- | --- |
| `team` checkout | callers acting as checkout. Sibling teams such as refunds don't get it in their searches. |
| `unit` payments | every team in payments |
| `function` engineering | every caller whose context names engineering |
| `company` | everyone in the company |

Scopes organise retrieval; they are not access control. Any caller can name any team (for example by passing `team: "checkout"`) and read its facts. See [Who can do what](run-punkd.md#who-can-do-what).

## Search cascade

A search looks at every scope on the caller's path (their team, its unit, their function, the company) and ranks results by `similarity × scope weight`. Default weights are team 1.00, unit 0.90, function 0.85, company 0.78. So when two facts are equally relevant, the closer one wins, but a company fact that matches much better still beats a weak team match:

| Fact | Similarity | Weight | Score |
| --- | --- | --- | --- |
| team: "checkout uses blue buttons on receipts" | 0.30 | 1.00 | 0.30 |
| company: "postmortem template lives in Notion" | 0.95 | 0.78 | **0.74** |

## Fact lifecycle

Facts are `active` until they are **superseded** by a newer fact, **archived**, or pass their **expiry** (`ttl_hours`). Only active, unexpired facts show up in searches and listings; the history stays in the store.

## Embeddings

Each fact is stored with the embedding model that indexed it. Searches only compare facts embedded by the model `punkd` is running now, so switching models hides older facts until they are re-stored.

See [Embedding providers](embeddings.md) for how to choose one.
