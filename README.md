# redis-rate-limiter

A distributed rate limiter in Go. With one counter per server, three servers behind a load balancer let **three times** the limit through. This one keeps the counter in Redis and makes "check and increment" a single atomic Lua script, so the limit holds across any number of instances.

```
$ loadtest/local-compare.sh
memory  backend:  30 allowed,  30 denied (limit 10, 3 instances, 60 requests)
redis   backend:  10 allowed,  50 denied (limit 10, 3 instances, 60 requests)
```

The same through Docker, three instances behind nginx round robin, with a k6 burst of 60 requests from one API key (10 virtual users):

| Backend | Allowed | Denied | p95 latency | k6 threshold |
|---|---|---|---|---|
| memory | 30 | 30 | 6.6 ms | `allowed > 10` ✓ (over-admits 3x) |
| redis | 10 | 50 | 5.0 ms | `allowed <= 10` ✓ |

With Redis stopped mid-run, every request still got `200` (fail-open), `/readyz` returned `503`, and `ratelimit_decisions_total{decision="fail_open"}` counted them.

## Why
Every public API needs rate limits: on login and password reset to stop brute force, on AI endpoints to cap spend, on everything else to stop one client starving the rest. The first version people write is an in-memory counter. It works on a laptop and breaks the day you add a second instance, or when two requests race for the last slot. This project shows the failure and the fix, with tests that prove both.

## Features
- **Two algorithms**, each one atomic Lua script:
  - **Sliding window counter**: `limit` requests in any `window`-long period, using O(1) memory per key (current count + previous count weighted by overlap).
  - **Token bucket**: bursts up to `limit`, then a steady `limit / window` rate. `AllowN` charges weighted costs (e.g. LLM tokens instead of requests).
- **Redis time, not server time**: `redis.call('TIME')` inside the script, so clock skew between app servers can't widen the window.
- **Redis Cluster ready**: one hash key per caller, wrapped in a `{hash tag}`; callers can't inject braces to move slots (fuzz-tested).
- **`net/http` middleware**: `RateLimit-Limit` / `-Remaining` / `-Reset` headers, `429` with `Retry-After` (rounded up) and an RFC 9457 problem body.
- **Real client IPs**: `X-Forwarded-For` is only trusted when the request comes from a configured proxy, walked right to left; IPv6 clients are grouped by `/64`. API keys are hashed before they become Redis keys.
- **Failure handling**: 50 ms timeout on every check, a circuit breaker after 5 consecutive Redis errors, and **fail-open or fail-closed** chosen per route.
- **Operations**: `/healthz`, `/readyz` (pings Redis), Prometheus `/metrics` (decisions, backend errors, check latency histogram), JSON logs, graceful shutdown, config validated at startup.

## Architecture
```mermaid
flowchart LR
  c[Client] --> lb[nginx round robin]
  lb --> a1[app1] & a2[app2] & a3[app3]
  a1 & a2 & a3 -->|EVALSHA sliding_window.lua| r[(Redis)]
```
Details, numbers and failure modes: [ARCHITECTURE.md](ARCHITECTURE.md).

## Decisions and trade-offs
| Decision | Why | ADR |
|---|---|---|
| Sliding window counter as the default | Close to exact, O(1) memory, no 2x burst at window edges like a fixed window | [0001](docs/decisions/0001-sliding-window-counter.md) |
| Lua script instead of `MULTI`/`WATCH` | One round trip, no retry loop under contention, the decision itself is atomic | [0002](docs/decisions/0002-lua-for-atomicity.md) |
| Fail-open by default, fail-closed per route | Redis down shouldn't take the API down; but login and paid AI routes must not lose protection | [0003](docs/decisions/0003-fail-open-default.md) |
| Hand-written Prometheus output | Five metrics don't justify a dependency tree | — |

## Run locally
```bash
go test -race ./...                                  # unit + miniredis tests
redis-server --port 6390 --daemonize yes
REDIS_URL=redis://127.0.0.1:6390/0 go test -race ./...   # + real-Redis tests
loadtest/local-compare.sh                            # 3 real processes, memory vs redis

# Docker: 3 instances behind nginx + Redis, then a k6 burst
LIMITER_BACKEND=memory docker compose -f deploy/docker-compose.yml up --build -d
k6 run -e BACKEND=memory loadtest/burst.js           # passes when allowed > LIMIT
LIMITER_BACKEND=redis  docker compose -f deploy/docker-compose.yml up --build -d
k6 run -e BACKEND=redis loadtest/burst.js            # passes when allowed <= LIMIT

scripts/check.sh --full                              # format, vet, race tests, vulns, secret scan
```
Configuration: see [.env.example](.env.example).

Use it as a library:
```go
rdb := redis.NewClient(&redis.Options{Addr: "localhost:6379"})
lim, _ := redislimiter.NewSlidingWindow(rdb, limiter.Rule{Limit: 100, Window: time.Minute}, "")
ips, _ := middleware.NewIPResolver([]string{"10.0.0.0/8"})
mw, _ := middleware.New(middleware.Config{
    Name: "login", Limiter: breaker.New(lim, 5, 5*time.Second),
    Key: middleware.ByIP(ips), FailOpen: false,
})
http.Handle("POST /login", mw(loginHandler))
```

## Quality
- **Tests**: algorithm behaviour with a controlled Redis clock (window weighting, exact `Retry-After`, TTLs, clock going backwards), **200 goroutines racing for 50 slots → exactly 50** on miniredis and real Redis, script reload after `SCRIPT FLUSH`, Redis down, breaker states, middleware headers and failure modes, IP spoofing cases, and the three-instance comparison. Run with `-race`.
- **Fuzzing**: `FuzzRedisKey` (hash tag can't be moved), `FuzzClientIP` (no panics, always a valid address).
- **Benchmark** (Apple M-series laptop, local Redis, 10 parallel workers): ~28 µs per check, ~36k checks/s from one client. Run `REDIS_URL=... go test -bench RealRedis ./limiter/redislimiter/`.
- **Security**: [SECURITY.md](SECURITY.md).

## Limitations
- One Redis is a single point of failure for the limit (not for the API, if fail-open). Use Redis Sentinel/Cluster in production; on failover a few in-flight counts can be lost, which over-admits briefly.
- The sliding window counter is an approximation: it assumes requests in the previous window were evenly spread.
- `Retry-After` is a hint: a client that retries at that moment can still be denied if others used the room first.
- The demo hashes API keys but doesn't authenticate them; a real service must verify keys first, or attackers can mint new keys to get fresh limits.

## License
MIT
