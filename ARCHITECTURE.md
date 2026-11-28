# Architecture

## Overview
Requests pass through `middleware.New`, which derives a key (hashed API key, or client IP), asks a `limiter.Limiter` for a decision, and either forwards the request or answers `429`. The Redis limiters run one Lua script per decision, so the read-decide-write step is atomic across all app instances. A circuit breaker sits in front of Redis so an outage costs one timeout per few requests, not one per request.

```mermaid
flowchart LR
  user[Client] --> lb[nginx / load balancer]
  lb --> app[App instances x N: middleware + breaker]
  app -->|EVALSHA, 1 round trip| redis[(Redis: one hash per caller, TTL 2x window)]
  app --> handler[Your handler]
```

## Numbers
| | Value |
|---|---|
| Cost per decision | 1 Redis round trip, 1 hash key; ~28 µs measured locally with 10 parallel workers |
| Throughput from one client | ~36k decisions/s measured (single local Redis, M-series laptop) |
| Memory per active caller | 1 hash with 3 small fields (sliding) or 2 (token bucket), expires after 2 windows |
| Latency budget | limiter timeout 50 ms; `ReadTimeout`/`WriteTimeout` 100 ms on the Redis client |
| 1M active callers | roughly 100 MB of Redis memory (order of magnitude; measure with `MEMORY USAGE`) |

## Components
| Part | Responsibility | Code |
|---|---|---|
| Contract | `Limiter`, `Result`, `Rule`, key validation, hash-tagged key builder | `limiter/limiter.go` |
| Baseline | Per-instance fixed window with bounded key table | `limiter/memory/` |
| Distributed | Sliding window counter and token bucket as Lua scripts, `EVALSHA` with automatic reload | `limiter/redislimiter/` |
| Breaker | Opens after 5 consecutive backend errors, half-open after cooldown | `limiter/breaker/` |
| Middleware | Key extraction, timeout, headers, problem responses, fail-open/closed, metrics | `middleware/` |
| Demo | Env config, routes, health, readiness, metrics, graceful shutdown | `cmd/demo/` |

## Data flow for one request
1. `KeyFunc` builds the key: `key:<sha256(api key)[:12]>` if the header is present, else `ip:<addr>` / `ip6:<addr>/64`. The IP comes from `X-Forwarded-For` only if the peer is a trusted proxy.
2. The middleware calls the breaker with a 50 ms deadline. If the breaker is open, it returns at once.
3. The script runs in Redis: read the caller's hash, roll windows if needed, compute the weighted count, compare with the limit, increment and set the TTL only when allowed. Returns `{allowed, remaining, retry_ms, reset_ms}`.
4. The middleware writes `RateLimit-*` headers; on deny, `Retry-After` and a `429` problem body; on backend error, either forwards (fail-open) or returns `503` (fail-closed).

## Data model
Redis only; no database. Key `rl:sw:{<caller key>}` → hash `s` (current window start, ms), `c` (current count), `p` (previous count). Token bucket: `rl:tb:{<caller key>}` → `t` (tokens), `ts` (last refill, ms). Every key has a TTL, so idle callers cost nothing.

## Caching
None; the limiter is the shared state. Scripts are cached in Redis by SHA and reloaded on `NOSCRIPT`.

## Rate limiting and quotas
This is the project. Algorithms, keys and headers above; choice of algorithm in ADR 0001.

## Failure modes
| Failure | Behaviour |
|---|---|
| Redis down / slow | Timeout after 50 ms → breaker opens after 5 errors for 5 s → fail-open (default) or `503` per route. `/readyz` reports 503. Metric `ratelimit_backend_errors_total`. |
| Redis restarted | Counts reset (over-admits for at most one window); script cache reloaded automatically. |
| Redis failover (replica promoted) | Async replication can drop the last few increments: brief over-admission. |
| App clock skew | No effect: time comes from Redis. |
| Spoofed `X-Forwarded-For` | Ignored unless the peer is a trusted proxy; leftmost spoofed entries skipped. |
| Many distinct keys (IP rotation) | Each key costs one small hash with a TTL; IPv6 grouped by /64. Edge/WAF limits still needed for floods. |

## Scaling and bottlenecks
App instances scale horizontally with no coordination. Redis is the bottleneck: one instance handles tens of thousands of these scripts per second. Beyond that, Redis Cluster: the hash tag keeps each caller's state in one slot, and callers spread across slots. For very hot single keys (one huge tenant), use a local pre-limiter (allow a small per-instance budget, then consult Redis) and accept slight over-admission.

## Decisions and trade-offs
| Decision | Why | Alternative rejected |
|---|---|---|
| Sliding window counter | O(1) memory, smooth, close to exact | Sliding log (memory grows with limit), fixed window (edge bursts) |
| Lua script | Atomic decision in one round trip | `MULTI`/`WATCH` (retry loops under contention), `INCR`+`EXPIRE` (fixed window only, two commands) |
| Fail-open default | Availability of the API over strictness for general routes | Fail-closed everywhere (Redis outage = full outage) |
