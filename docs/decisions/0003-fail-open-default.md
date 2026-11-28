# 0003: Fail open by default, fail closed per route

- Status: accepted
- Date: 2026-11-27

## Context
When Redis is down or slow, the limiter can't decide. Either we let requests through (lose protection) or reject them (lose availability).

## Decision
- Each check has a 50 ms timeout; a circuit breaker opens after 5 consecutive backend errors for 5 s, so an outage doesn't add a timeout to every request.
- `FailOpen` is set **per middleware instance**. Default `true` for general traffic. Routes where losing the limit is dangerous (login, password reset, OTP, payments, paid AI calls) should use `false` and return `503` with `Retry-After`.
- `/readyz` reports Redis down so the orchestrator and alerts see it; the metric `ratelimit_decisions_total{decision="fail_open"}` counts how much traffic passed unchecked.

## Consequences
- A Redis outage degrades protection on general routes for its duration; it doesn't take the API down.
- Sensitive routes become unavailable during an outage instead of unprotected. Tested: `TestBackendErrorFailOpen`, `TestBackendErrorFailClosed`, `TestRedisDownFailOpenAndReadiness`.
