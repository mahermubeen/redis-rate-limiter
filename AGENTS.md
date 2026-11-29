# AGENTS.md

## Project
- **What it is:** a distributed rate limiter in Go: sliding-window-counter and token-bucket algorithms as atomic Redis Lua scripts, `net/http` middleware, and a demo service that runs as 3 instances behind nginx.
- **Stack:** Go 1.27, go-redis v9, Redis 8; tests use miniredis plus a real Redis when `REDIS_URL` is set.
- **Run:** `go test -race ./...` · `REDIS_URL=redis://127.0.0.1:6379/0 go test -race ./...` · `go run ./cmd/demo` · `loadtest/local-compare.sh` · `LIMITER_BACKEND=redis docker compose -f deploy/docker-compose.yml up --build` + `k6 run loadtest/burst.js`
- **Layout:** `limiter/` contract + `memory/` (baseline) + `redislimiter/` (Lua scripts, embedded) + `breaker/`; `middleware/` (headers, client IP, metrics, fail-open/closed); `cmd/demo/`; `deploy/`; `loadtest/`; `docs/decisions/`.
- **Never touch:** `go.sum` by hand.
- **Project-specific rules:**
  - Every limiter decision is one Lua script: never split read and write into two round trips (it reintroduces the race).
  - Time comes from `redis.call('TIME')`, never from the app server.
  - Keys go through `limiter.RedisKey` (hash tag for Redis Cluster). Raw API keys never reach Redis or logs.
  - `X-Forwarded-For` is only read when the peer is in `TRUSTED_PROXIES`.
  - Changing a Lua script needs tests on both miniredis and real Redis (`REDIS_URL`).

<!-- BEGIN:ai-repo-kit -->
## Engineering standards (ai-repo-kit)

These rules apply to every AI agent and human working in this repo. Details live in `docs/standards/`. When this section and a project rule above disagree, the project rule wins.

### The loop for every change
1. **Understand first.** Read the code you will touch and the code that calls it. Trace where the data comes from and where it goes. Do not guess at APIs: read the installed version's source or docs.
2. **Plan in small steps.** One concern per step. If a task touches more than ~5 files or one layer, write the steps down before coding.
3. **Test with the change.** New behaviour gets a test; a bug fix gets a test that failed before the fix. See `docs/standards/TESTING.md`.
4. **Run the gate.** `scripts/check.sh` (fast) after every change; `scripts/check.sh --full` before saying a feature is done or opening a PR.
5. **Review your own diff** against `docs/standards/REVIEW.md` as if a stranger wrote it.
6. **Report with evidence:** what changed, the commands you ran and their real results, what you could not verify, and any risk left.

### Definition of done
- `scripts/check.sh --full` passes, or every failure is reported with its cause and is shown to be pre-existing.
- Nothing in the summary is "SKIPPED" without saying so to the user.
- Tests cover the new behaviour and its edge cases (empty, null, max size, invalid input, unauthorised user, concurrent call).
- No new secret, credential, personal data or absolute local path in the diff.
- Docs updated where behaviour changed: README, `SECURITY.md` (new risk), `EVALS.md` (AI behaviour), ADR in `docs/decisions/` (hard-to-reverse choice).

### Never
- Commit or print secrets, `.env` files, tokens, private keys, or real personal data. Use `.env.example` and fictional data (`@example.com`, `+1 555 01xx`).
- Make a check pass by weakening it: no deleting or skipping tests, `eslint-disable`, `@ts-ignore`, `# type: ignore`, `# noqa`, `--no-verify`, lowered coverage or audit levels, or loosened security config, unless the user explicitly approves it. If you must, add a comment saying why.
- Build SQL, shell commands, HTML or file paths by concatenating user input. Use parameters, escaping and allow-lists.
- Trust model output, request bodies, query strings, headers, files, webhooks or third-party API responses without validating them.
- Add a dependency without saying why, checking it is maintained, and checking its licence. Prefer the platform/stdlib.
- Call a secret-keyed or paid service (Supabase `service_role`, LLM APIs, S3 credentials, Stripe secret, email/SMS) from frontend or mobile code. Route it through the backend, which applies auth, rate limits and budget caps.
- Create a table that holds user or tenant data without enabling Row Level Security and adding policies in the same migration.
- Edit generated files (lockfiles by hand, migrations already applied, codegen output, build output).
- Run destructive or outward-facing commands (force-push, history rewrite, `DROP`, deleting data, deploying, sending email/messages, publishing packages) without the user's explicit go-ahead.
- Say something works without having run it.
- Add AI attribution anywhere: no `Co-Authored-By:` trailer for an AI tool or bot (Claude, Copilot, Cursor, Codex, Gemini, ...), no "Generated with ..." line in commits or PR descriptions, no AI tool email as author or committer, no "written by AI" comments in code. The human who commits is the only author. `.githooks/commit-msg` rejects these trailers and `scripts/public-ready.sh` fails on them in history.

### Where the rules are
| Topic | File |
|---|---|
| Clean code, OOP/SOLID, error handling, typing | `docs/standards/CODE_QUALITY.md` |
| Data structures, algorithm patterns, complexity, frontend performance | `docs/standards/DSA_PERFORMANCE.md` |
| Schema, constraints, migrations, transactions, RLS, indexes | `docs/standards/DATABASE.md` |
| Caching, rate limiting, queues, scaling, distributed systems | `docs/standards/SYSTEM_DESIGN.md` |
| REST API design, status codes, errors, client → backend → service | `docs/standards/API_DESIGN.md` |
| What and how to test, per layer and stack | `docs/standards/TESTING.md` |
| Security checklist (OWASP web, API, LLM, mobile) | `docs/standards/SECURITY_CHECKLIST.md` |
| AI/LLM features: evals, RAG, agents, cost caps, prompt injection | `docs/standards/AI_FEATURES.md` |
| Hostile-user pass before release | `docs/standards/BREAK_IT.md` |
| Self-review before "done" | `docs/standards/REVIEW.md` |
| Before making a repo public | `docs/standards/PUBLIC_REPO_CHECKLIST.md` |
| Before shipping to production | `docs/standards/PRODUCTION_READINESS.md` |

### Starting a new project from scratch
Set these up in the first commit, before features, so every later change is checked:
1. Language strict mode (TS `strict`, mypy/pyright strict, `-D warnings`), formatter, linter.
2. A test runner with one passing test, and `lint`/`typecheck`/`test`/`build` scripts the gate can find.
3. `.gitignore` (env files, keys, build output), `.env.example`, input validation at every boundary (zod / pydantic / etc.).
4. If there is a database: migrations from the first table, constraints, and RLS with policies on every user/tenant table. If there is a paid API: it's called only from the backend, with a provider-side budget cap and per-user quotas from day one.
5. `README.md` (problem, run, architecture, decisions), `ARCHITECTURE.md` (load numbers, caching, rate limiting, data model), `SECURITY.md`, `LICENSE`, and `EVALS.md` if there is any AI feature.
6. CI running `scripts/check.sh --full` plus secret scanning, then build features in small, tested, reviewed steps.

### Commands
```bash
scripts/check.sh            # fast gate: secrets, format, lint, types, unit tests
scripts/check.sh --full     # + build, e2e, dependency audit, SAST, history secret scan
scripts/public-ready.sh     # is this repo safe to make public?
```
Per-project settings for the gate live in `.checkrc`.
<!-- END:ai-repo-kit -->
