#!/usr/bin/env bash
# /api/log ingestion-gate PoC orchestrator.
#
# Brings up NewAPI + MySQL + Redis + a fake OpenAI-compatible upstream, drives
# real chat/stream/embedding traffic through NewAPI, snapshots GET /api/log/
# once per second, then runs analyze.py to decide the Phase 0 billing gate.
#
# This is a development PoC. It publishes NewAPI on 127.0.0.1:${POC_PORT:-13001} only.
#
# Requirements: docker + compose plugin, curl, jq, openssl, and a working
# python3/python/py (the Windows Store python3 stub is auto-skipped).
# Usage:
#   NEWAPI_IMAGE=<new-api image tag> ./run-poc.sh
# Optional:
#   POC_PORT=13001  POLL_SECONDS=1  DURATION_SECONDS=60  REQUESTS=30  KEEP=1
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
compose_file="$here/docker-compose.yml"
compose_extra_file=${COMPOSE_EXTRA_FILE:-}
project="${COMPOSE_PROJECT_NAME:-unaapi-billing-log-poc}"
poc_port="${POC_PORT:-13001}"
export POC_PORT="$poc_port"
base_url="http://127.0.0.1:${poc_port}"
snap_dir="$here/snapshots"
poll_seconds="${POLL_SECONDS:-1}"
duration_seconds="${DURATION_SECONDS:-60}"
requests="${REQUESTS:-30}"

: "${NEWAPI_IMAGE:?set NEWAPI_IMAGE to a new-api docker image tag}"
export NEWAPI_IMAGE
export MYSQL_ROOT_PASSWORD="$(openssl rand -hex 24)"
export MYSQL_PASSWORD="$(openssl rand -hex 24)"
export SESSION_SECRET="$(openssl rand -hex 32)"
POC_ROOT_PASSWORD="$(openssl rand -hex 24)"

cookie_jar="$(mktemp)"
newapi_user_id=""

fail() { echo "FAIL: $*" >&2; exit 1; }
[[ "$poc_port" =~ ^[0-9]+$ ]] && (( poc_port >= 1024 && poc_port <= 65535 )) \
  || fail "POC_PORT must be an integer between 1024 and 65535"

compose() {
  local files=(-f "$compose_file")
  [[ -n "$compose_extra_file" ]] && files+=(-f "$compose_extra_file")
  docker compose -p "$project" "${files[@]}" "$@"
}

cleanup() {
  rm -f "$cookie_jar"
  if [[ "${KEEP:-0}" != "1" ]]; then
    compose down -v --remove-orphans >/dev/null 2>&1 || true
  fi
}
trap cleanup EXIT

for tool in docker curl openssl; do
  command -v "$tool" >/dev/null 2>&1 || fail "$tool is required"
done
docker compose version >/dev/null 2>&1 || fail "docker compose plugin is required"

# Resolve a working Python (the Windows Store `python3` shim exits without
# running anything). Prefer a real interpreter, then the py launcher.
PY=""
for cand in python3 python py; do
  if command -v "$cand" >/dev/null 2>&1 && "$cand" -c "import sys" >/dev/null 2>&1; then
    PY="$cand"; break
  fi
done
[[ -n "$PY" ]] || fail "no working python found (need python3/python/py)"

# 宿主机不要求安装 jq；所有 JSON 契约解析统一走已验证的 Python。
json_success() {
  printf '%s' "$1" | "$PY" -c 'import json,sys
try: print("true" if bool(json.load(sys.stdin).get("success", False)) else "false")
except Exception: print("false")'
}
json_user_id() {
  printf '%s' "$1" | "$PY" -c 'import json,sys
try: print(json.load(sys.stdin).get("data", {}).get("id", ""))
except Exception: print("")'
}
normalize_logs() {
  "$PY" -c 'import json,sys
try:
 d=json.load(sys.stdin).get("data", [])
 if isinstance(d, dict): d=d.get("items", d.get("records", []))
 print(json.dumps(d if isinstance(d, list) else [], separators=(",", ":")))
except Exception: print("[]")'
}
json_pretty() { "$PY" -m json.tool; }

echo "== bringing up stack =="
compose up -d --wait || fail "compose up failed"

echo "== waiting for NewAPI to answer =="
for _ in $(seq 1 60); do
  if curl -fsS --max-time 3 "$base_url/api/status" >/dev/null 2>&1; then
    break
  fi
  sleep 1
done
curl -fsS --max-time 3 "$base_url/api/status" >/dev/null 2>&1 \
  || fail "NewAPI /api/status never became reachable"

# --- helpers -------------------------------------------------------------
# NewAPI uses a session cookie + a per-session access token header
# (New-Api-User) for management APIs. The first registered user becomes root.
api() {
  # api <method> <path> [json-body]
  local method="$1" path="$2" body="${3:-}"
  local args=(-sS -c "$cookie_jar" -b "$cookie_jar" -X "$method"
              -H 'Content-Type: application/json')
  [[ -n "$newapi_user_id" ]] && args+=(-H "New-Api-User: $newapi_user_id")
  [[ -n "$body" ]] && args+=(--data "$body")
  curl "${args[@]}" "$base_url$path"
}

echo "== initializing NewAPI root user =="
setup_body="$(printf '{"username":"pocadmin","password":"%s","confirmPassword":"%s","SelfUseModeEnabled":true,"DemoSiteEnabled":false}' "$POC_ROOT_PASSWORD" "$POC_ROOT_PASSWORD")"
setup="$(api POST /api/setup "$setup_body" 2>/dev/null || true)"
[[ "$(json_success "$setup")" == "true" ]] || fail "NewAPI setup failed: $setup"
login_body="$(printf '{"username":"pocadmin","password":"%s"}' "$POC_ROOT_PASSWORD")"
login="$(api POST /api/user/login "$login_body" 2>/dev/null || true)"
[[ "$(json_success "$login")" == "true" ]] || fail "could not log into initialized NewAPI root user"
newapi_user_id="$(json_user_id "$login")"
[[ -n "$newapi_user_id" && "$newapi_user_id" != "null" ]] || fail "no root user id from login"
echo "== creating channel to fake upstream =="
chan_body='{"name":"poc-fake","type":1,"key":"sk-fake-upstream","base_url":"http://fake-upstream","models":"deepseek-v3,text-embedding-ada-002","group":"default"}'
chan="$(api POST /api/channel/ '{"mode":"single","channel":'"$chan_body"'}' 2>/dev/null || true)"
[[ "$(json_success "$chan")" == "true" ]] \
  || fail "channel create failed: $chan"

echo "== creating access token =="
tok="$(api POST /api/token/ \
  '{"name":"poc","remain_quota":100000000,"unlimited_quota":true,"expired_time":-1}' || true)"
[[ "$(json_success "$tok")" == "true" ]] \
  || fail "token create failed: $tok"
# 列表接口只返回掩码 key；从隔离 PoC 数据库读取刚创建的数字 ID 与原始 key，仅用于合成流量。
token_row="$(compose exec -T mysql mysql -N -B -uroot -p"$MYSQL_ROOT_PASSWORD" new_api \
  -e "SELECT id, tokens.key FROM tokens WHERE user_id=${newapi_user_id} AND name='poc' ORDER BY id DESC LIMIT 1" 2>/dev/null || true)"
read -r expected_token_id sk <<< "$token_row"
[[ "$expected_token_id" =~ ^[1-9][0-9]*$ && -n "$sk" ]] || fail "could not read created token id/key from isolated database"
echo "Expected NewAPI token attribution id: $expected_token_id"
auth="Authorization: Bearer sk-$sk"

echo "== waiting for channel cache to accept synthetic traffic =="
channel_ready=0
if [[ "${TIMEOUT_PROBE:-0}" == "1" ]]; then
  # The timeout overlay deliberately makes chat fail; wait for cache refresh
  # without treating a successful relay request as its readiness signal.
  sleep 3
  channel_ready=1
else
  for _ in $(seq 1 75); do
    code="$(curl -sS --max-time 10 -o /dev/null -w '%{http_code}' "$base_url/v1/chat/completions" -H "$auth" \
      -H 'Content-Type: application/json' \
      --data '{"model":"deepseek-v3","messages":[{"role":"user","content":"warmup"}]}' || true)"
    if [[ "$code" == "200" ]]; then channel_ready=1; break; fi
    sleep 1
  done
fi
[[ "$channel_ready" == "1" ]] || fail "channel cache did not accept synthetic traffic within 75s"

if [[ "${TIMEOUT_PROBE:-0}" == "1" ]]; then
  echo "== injecting delayed upstream response =="
  started_ns=$(date +%s%N)
  response=$(curl -sS --max-time 5 -w '\n%{http_code}' "$base_url/v1/chat/completions" -H "$auth" \
    -H 'Content-Type: application/json' \
    --data '{"model":"deepseek-v3","messages":[{"role":"user","content":"timeout probe"}]}' || true)
  elapsed_ms=$(( ($(date +%s%N) - started_ns) / 1000000 ))
  status=${response##*$'\n'}
  body=${response%$'\n'*}
  [[ "$status" =~ ^(408|500|502|503|504)$ ]] || fail "timeout probe status=$status body=$body"
  (( elapsed_ms >= 700 && elapsed_ms <= 2500 )) || fail "timeout probe status=$status elapsed=${elapsed_ms}ms body=$body, expected relay timeout window"
  [[ "$body" != *"slow-upstream"* && "$body" != *"sk-fake-upstream"* ]] || fail "timeout response leaked upstream details"
  printf 'NEWAPI_TIMEOUT_POC_PASS status=%s elapsed_ms=%s\n' "$status" "$elapsed_ms"
  exit 0
fi

# --- snapshot loop (background) -----------------------------------------
rm -rf "$snap_dir"; mkdir -p "$snap_dir"
snapshot_pid=""
start_snapshots() {
  (
    i=0
    end=$(( $(date +%s) + duration_seconds ))
    while [[ $(date +%s) -lt $end ]]; do
      now="$("$PY" -c 'import time;print(time.time())')"
      logs="$(api GET '/api/log/?p=0&page_size=200&type=2' 2>/dev/null \
              | normalize_logs 2>/dev/null || echo '[]')"
      printf '{"observed_at":%s,"logs":%s}\n' "$now" "$logs" \
        > "$snap_dir/$(printf '%05d' "$i").json"
      i=$((i+1))
      sleep "$poll_seconds"
    done
  ) &
  snapshot_pid=$!
}

echo "== driving traffic + snapshotting /api/log for ${duration_seconds}s =="
start_snapshots

# Drive a mix of non-stream chat, streaming chat, and embeddings.
for n in $(seq 1 "$requests"); do
  curl -fsS --max-time 10 -o /dev/null "$base_url/v1/chat/completions" -H "$auth" \
    -H 'Content-Type: application/json' \
    --data '{"model":"deepseek-v3","messages":[{"role":"user","content":"ping '"$n"'"}]}' || fail "non-stream chat request failed at iteration $n"
  curl -fsS --max-time 10 -o /dev/null "$base_url/v1/chat/completions" -H "$auth" \
    -H 'Content-Type: application/json' -H 'Accept: text/event-stream' \
    --data '{"model":"deepseek-v3","stream":true,"messages":[{"role":"user","content":"stream '"$n"'"}]}' || fail "stream chat request failed at iteration $n"
  curl -fsS --max-time 10 -o /dev/null "$base_url/v1/embeddings" -H "$auth" \
    -H 'Content-Type: application/json' \
    --data '{"model":"text-embedding-ada-002","input":"vec '"$n"'"}' || fail "embedding request failed at iteration $n"
  sleep 0.3
done

echo "== waiting for snapshot loop to finish =="
[[ -n "$snapshot_pid" ]] && wait "$snapshot_pid" 2>/dev/null || true

echo "== analyzing =="
# 即使硬门失败也继续打印证据样本，再以 analyzer 的退出码结束。
if "$PY" "$here/analyze.py" "$snap_dir"; then
  verdict=0
else
  verdict=$?
fi

echo
echo "Snapshots kept in: $snap_dir"
echo "Raw NewAPI log sample:"
api GET '/api/log/?p=0&page_size=3&type=2' | json_pretty 2>/dev/null || true

exit $verdict
