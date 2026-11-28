# Security

## Reporting a vulnerability

Please report privately via GitHub → Security → "Report a vulnerability". Don't open a public issue. You'll get a reply within 7 days.

## Risks considered

| Risk | How it's handled |
|---|---|
| Secrets | No secrets needed; `REDIS_URL` from the environment (see `.env.example`); `.env*` gitignored; gitleaks in pre-commit and CI. |
| Bypassing the limit with a spoofed IP | `X-Forwarded-For` is read only when the direct peer is in `TRUSTED_PROXIES`, walked right to left, stopping at the first untrusted address (`middleware/clientip.go`, `TestClientIP`). |
| Bypassing the limit by rotating IPv6 addresses | IPv6 clients are keyed by their `/64` (`ByIP`, `TestByIPGroupsIPv6By64`). |
| Bypassing the limit by racing requests | Check and increment happen in one Lua script; 200 concurrent callers for 50 slots get exactly 50 (`assertExactUnderRace`, miniredis and real Redis). |
| Bypassing via many servers | State is shared in Redis; time comes from Redis (`TestThreeInstancesMemoryOverAdmitsRedisHolds`, `loadtest/local-compare.sh`). |
| Key injection / Redis Cluster slot tricks | Keys are length-limited and braces replaced before wrapping in the hash tag (`limiter.RedisKey`, `FuzzRedisKey`). |
| Leaking API keys | API keys are SHA-256 hashed (truncated) before being used as Redis keys; never logged. |
| Limiter outage = API outage, or = no protection | Timeout + circuit breaker; fail-open or fail-closed chosen per route. Use fail-closed for login, password reset, payments and paid AI routes. |
| Memory exhaustion (memory backend) | Key table capped (`WithMaxKeys`); expired windows evicted; new keys denied when full. |
| Memory exhaustion (Redis) | Every key has a TTL of at most 2 windows; windows capped at 7 days; compose sets `maxmemory` with `volatile-ttl`. |
| Error details leaking | Problem responses never include backend errors (`TestBackendErrorFailClosed`). |
| Slowloris / huge headers on the demo | `ReadHeaderTimeout`, read/write/idle timeouts, `MaxHeaderBytes` 16 KiB. |
| Container | Distroless static image, non-root user, read-only filesystem in compose, Redis not published to the host, nginx bound to 127.0.0.1. |
| Dependencies | Two direct dependencies (go-redis; miniredis for tests only); `govulncheck` in the gate; Dependabot; CodeQL. |

## Break-it passes
- 2026-11-27, local: spoofed `X-Forwarded-For` from an untrusted peer, garbage hops, IPv4-mapped IPv6, 200-way races, Redis killed mid-run, `SCRIPT FLUSH`, Redis clock moved backwards, keys with braces (fuzzed). All handled; each case is a test.

## Known gaps
- The demo doesn't authenticate API keys. A real deployment must verify the key before using it as the rate-limit identity, otherwise anyone can make up a new key per request.
- Flood protection (millions of distinct IPs) belongs at the edge (CDN/WAF); this limiter protects per-identity fairness and cost.
- No TLS to Redis in the compose demo (private network). Use `rediss://` and Redis ACLs in production.
