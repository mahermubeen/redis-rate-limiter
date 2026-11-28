# 0001: Sliding window counter as the default algorithm

- Status: accepted
- Date: 2026-11-27

## Context
We need "at most N requests per window" per caller, shared across many app instances, with predictable memory per caller and no burst at window boundaries.

## Options
| Algorithm | Accuracy | Memory per key | Problem |
|---|---|---|---|
| Fixed window (`INCR` + `EXPIRE`) | Edge burst: up to 2N in a short span across a boundary | 1 counter | Unfair bursts |
| Sliding window log (sorted set of timestamps) | Exact | O(N) entries | Memory grows with the limit; `ZREMRANGEBYSCORE` per request |
| **Sliding window counter** | Close to exact (assumes the previous window was evenly spread) | 3 small fields | Approximation |
| Token bucket | Exact for its model (burst + steady rate) | 2 fields | Different semantics: allows a full burst after idle time |

## Decision
Sliding window counter by default; token bucket offered for APIs that want explicit bursts and weighted costs (`AllowN`).

## Consequences
- O(1) memory and one hash per caller, expiring after two windows.
- `Retry-After` can be computed in closed form from the weights (tested: `TestSlidingWindowWeightsPreviousWindow`).
- Slight inaccuracy when traffic in the previous window was bunched at its start or end; acceptable for fairness and cost limits, not for billing.
