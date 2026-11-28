# 0002: One Lua script per decision

- Status: accepted
- Date: 2026-11-27

## Context
"Read the count, compare with the limit, increment" done as separate commands lets two instances both read 49 and both admit request 50 (and 51). The decision must be atomic in Redis.

## Options
1. `GET` then `INCR` from the app: racy.
2. `MULTI`/`EXEC` with `WATCH`: atomic, but under contention transactions abort and the app retries in a loop; more round trips.
3. `INCR` first, then compare: atomic for a fixed window only, and denied requests still consume the counter.
4. **Lua script** (`EVALSHA`): Redis runs scripts one at a time, so read-decide-write is atomic in one round trip.

## Decision
Every algorithm is one embedded Lua script, sent with `EVALSHA` (go-redis `Script.Run`, which falls back to `EVAL` on `NOSCRIPT`). The script reads time with `redis.call('TIME')` so app clocks don't matter, and touches only the one key passed in `KEYS[1]`, hash-tagged for Redis Cluster.

## Consequences
- Proven by `assertExactUnderRace` (200 callers, 50 slots, exactly 50) on miniredis and real Redis.
- Scripts must stay short: Redis is blocked while one runs. Both scripts are O(1).
- Changing a script requires tests on both miniredis and real Redis (rule in `AGENTS.md`).
