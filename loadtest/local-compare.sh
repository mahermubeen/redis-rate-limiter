#!/usr/bin/env bash
# Runs the same comparison as docker-compose + k6, without Docker: a local
# redis-server, three demo processes on different ports, and a round-robin
# client. Needs go, redis-server, redis-cli and curl.
set -euo pipefail

LIMIT=${LIMIT:-10}
REQUESTS=${REQUESTS:-60}
REDIS_PORT=${REDIS_PORT:-6391}
DEMO_API_KEY=${DEMO_API_KEY:-demo-client-1} # not a credential: the demo only hashes it into a rate-limit key
cd "$(dirname "$0")/.."

workdir=$(mktemp -d)
pids=()
cleanup() {
  for p in "${pids[@]:-}"; do [ -n "$p" ] && kill "$p" 2>/dev/null || true; done
  redis-cli -p "$REDIS_PORT" shutdown nosave >/dev/null 2>&1 || true
  rm -rf "$workdir"
}
trap cleanup EXIT

go build -o "$workdir/demo" ./cmd/demo
redis-server --port "$REDIS_PORT" --bind 127.0.0.1 --save '' --appendonly no --daemonize yes >/dev/null

wait_up() {
  local port=$1 i
  for i in $(seq 1 50); do
    curl -fsS "http://127.0.0.1:$port/healthz" >/dev/null 2>&1 && return 0
    sleep 0.1
  done
  echo "instance on :$port did not start" >&2; return 1
}

run_mode() {
  local backend=$1 port allowed=0 denied=0 i code
  pids=()
  for port in 8091 8092 8093; do
    ADDR="127.0.0.1:$port" LIMITER_BACKEND=$backend LIMIT=$LIMIT WINDOW=1h \
      REDIS_URL="redis://127.0.0.1:$REDIS_PORT/0" INSTANCE_ID="app$port" \
      "$workdir/demo" >"$workdir/$backend-$port.log" 2>&1 &
    pids+=("$!")
  done
  for port in 8091 8092 8093; do wait_up "$port"; done
  redis-cli -p "$REDIS_PORT" flushall >/dev/null

  for i in $(seq 0 $((REQUESTS - 1))); do
    port=$((8091 + i % 3))
    code=$(curl -s -o /dev/null -w '%{http_code}' -H "X-API-Key: $DEMO_API_KEY" "http://127.0.0.1:$port/api/hello")
    case $code in
      200) allowed=$((allowed + 1)) ;;
      429) denied=$((denied + 1)) ;;
      *) echo "unexpected status $code" >&2; exit 1 ;;
    esac
  done
  printf '%-7s backend: %3d allowed, %3d denied (limit %d, 3 instances, %d requests)\n' \
    "$backend" "$allowed" "$denied" "$LIMIT" "$REQUESTS"
  for p in "${pids[@]}"; do kill "$p" 2>/dev/null || true; wait "$p" 2>/dev/null || true; done
  pids=()
}

run_mode memory
run_mode redis
