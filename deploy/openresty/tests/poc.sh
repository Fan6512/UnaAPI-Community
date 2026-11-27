#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
compose="$root/docker-compose.poc.yml"
project="${COMPOSE_PROJECT_NAME:-unaapi-openresty-poc}"
base_url="${POC_BASE_URL:-http://127.0.0.1:18080}"
raw_key='sk-una-poc-secret-that-is-long-enough'
current_secret='0123456789abcdef0123456789abcdef'
previous_secret='abcdef0123456789abcdef0123456789'
user_id='0123456789abcdef0123456789abcdef'
api_key_id='abcdef0123456789abcdef0123456789'
current_version='v2'
previous_version='v1'

compose_cmd() {
  docker compose -p "$project" -f "$compose" "$@"
}

cleanup() {
  if [[ "${KEEP_POC:-0}" != '1' ]]; then
    compose_cmd down -v --remove-orphans >/dev/null 2>&1 || true
  fi
}
trap cleanup EXIT

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

hmac_hex() {
  local secret="$1" value="$2"
  printf '%s' "$value" | openssl dgst -sha256 -hmac "$secret" | awk '{print $NF}'
}

redis() {
  compose_cmd exec -T redis redis-cli --raw "$@"
}

request() {
  local body_file status curl_exit
  body_file="$(mktemp)"
  set +e
  status="$(curl --silent --show-error --max-time 5 --output "$body_file" --write-out '%{http_code}' "$@")"
  curl_exit=$?
  set -e
  RESPONSE_STATUS="${status:-0}"
  RESPONSE_BODY="$(cat "$body_file")"
  rm -f "$body_file"
  if [[ $curl_exit -ne 0 && "$RESPONSE_STATUS" == '000' ]]; then
    fail "curl exited $curl_exit for request: $*"
  fi
}

expect_status() {
  local expected="$1"
  shift
  request "$@"
  if [[ "$RESPONSE_STATUS" != "$expected" ]]; then
    fail "expected HTTP $expected, got $RESPONSE_STATUS; body=$RESPONSE_BODY; request=$*"
  fi
}

wait_redis() {
  local attempt
  for attempt in $(seq 1 30); do
    if [[ "$(redis PING 2>/dev/null || true)" == 'PONG' ]]; then
      return
    fi
    sleep 0.5
  done
  fail 'Redis did not become ready'
}

current_hash="$(hmac_hex "$current_secret" "$raw_key")"
previous_hash="$(hmac_hex "$previous_secret" "$raw_key")"
current_lookup_key="una:{apikey}:lookup:${current_version}:${current_hash}"
previous_lookup_key="una:{apikey}:lookup:${previous_version}:${previous_hash}"
lookup="{\"api_key_id\":\"$api_key_id\",\"user_id\":\"$user_id\",\"status\":\"active\"}"
auth_header="Authorization: Bearer $raw_key"
x_api_key_header="x-api-key: $raw_key"
x_goog_header="x-goog-api-key: $raw_key"

seed_healthy_current() {
  redis FLUSHDB >/dev/null
  redis SET una:gateway_cache:epoch 1 >/dev/null
  redis SET una:gateway_cache:ready ready >/dev/null
  redis SET "$current_lookup_key" "$lookup" >/dev/null
  redis HSET "una:user_status:$user_id" user_id "$user_id" status active provisioning_status ready version 1 >/dev/null
  redis HSET "una:wallet_balance:$user_id" user_id "$user_id" wallet_id "$user_id" balance 1.0000 freeze_balance 0.0000 version 1 >/dev/null
}

seed_previous_only() {
  redis FLUSHDB >/dev/null
  redis SET una:gateway_cache:epoch 1 >/dev/null
  redis SET una:gateway_cache:ready ready >/dev/null
  redis SET "$previous_lookup_key" "$lookup" >/dev/null
  redis HSET "una:user_status:$user_id" user_id "$user_id" status active provisioning_status ready version 1 >/dev/null
  redis HSET "una:wallet_balance:$user_id" user_id "$user_id" wallet_id "$user_id" balance 1.0000 freeze_balance 0.0000 version 1 >/dev/null
}

command -v docker >/dev/null 2>&1 || fail 'docker is required'
docker compose version >/dev/null 2>&1 || fail 'docker compose plugin is required'
command -v curl >/dev/null 2>&1 || fail 'curl is required'
command -v openssl >/dev/null 2>&1 || fail 'openssl is required'

compose_cmd up -d --build
wait_redis
seed_healthy_current

# Public routing and all three accepted credential forms.
expect_status 200 "$base_url/v1/models" -H "$auth_header"
expect_status 200 "$base_url/v1/models" -H "$x_api_key_header"
expect_status 200 "$base_url/v1/models" -H "$x_goog_header"
expect_status 404 "$base_url/api" -H "$auth_header"
expect_status 404 "$base_url/api/log" -H "$auth_header"
expect_status 404 "$base_url/health" -H "$auth_header"

# Query credentials, missing credentials, duplicate headers, and mixed sources fail closed.
expect_status 401 "$base_url/v1/models?key=$raw_key" -H "$auth_header"
expect_status 401 "$base_url/v1/models"
expect_status 401 "$base_url/v1/models" -H "$auth_header" -H "$x_api_key_header"
expect_status 400 "$base_url/v1/models" -H "$auth_header" -H "$auth_header"
expect_status 401 "$base_url/v1/models" -H "$x_api_key_header" -H "$x_api_key_header"

# Public callers cannot forge Una identity headers. The fake upstream also
# proves alternate credential headers were removed and Authorization normalized.
expect_status 200 "$base_url/v1/models" -H "$x_api_key_header" -H 'X-Una-User-ID: attacker' -H 'X-Una-API-Key-ID: attacker'
[[ "$RESPONSE_BODY" == *"\"user_id\":\"$user_id\""* ]] || fail "user identity header was not overwritten: $RESPONSE_BODY"
[[ "$RESPONSE_BODY" == *"\"api_key_id\":\"$api_key_id\""* ]] || fail "API key identity header was not overwritten: $RESPONSE_BODY"

# Business denials and damaged derived cache states.
redis HSET "una:user_status:$user_id" status suspended >/dev/null
expect_status 403 "$base_url/v1/models" -H "$auth_header"
redis HSET "una:user_status:$user_id" status active >/dev/null
redis HSET "una:wallet_balance:$user_id" balance -0.0000 >/dev/null
expect_status 402 "$base_url/v1/models" -H "$auth_header"
redis HSET "una:wallet_balance:$user_id" balance 1.0000 freeze_balance NaN >/dev/null
expect_status 503 "$base_url/v1/models" -H "$auth_header"
redis HSET "una:wallet_balance:$user_id" freeze_balance 0.0000 user_id ffffffffffffffffffffffffffffffff >/dev/null
expect_status 503 "$base_url/v1/models" -H "$auth_header"
redis HSET "una:wallet_balance:$user_id" user_id "$user_id" >/dev/null
redis SET "$current_lookup_key" not-json >/dev/null
expect_status 503 "$base_url/v1/models" -H "$auth_header"

# A previous-HMAC hit emits one idempotent migration request but must not create
# a current lookup that MySQL/Business Worker does not own.
seed_previous_only
expect_status 200 "$base_url/v1/models" -H "$auth_header"
[[ "$RESPONSE_BODY" == *'"migrated":"1"'* ]] || fail "old HMAC hit was not marked: $RESPONSE_BODY"
[[ "$(redis EXISTS "$current_lookup_key")" == '0' ]] || fail 'gateway created current lookup outside Business Worker authority'
[[ "$(redis XLEN una:hmac_migrations)" == '1' ]] || fail 'expected one HMAC migration event'
expect_status 200 "$base_url/v1/models" -H "$auth_header"
[[ "$(redis XLEN una:hmac_migrations)" == '1' ]] || fail 'duplicate HMAC migration event emitted'

# Wrong-type migration structures fail closed before a marker can suppress a missing event.
seed_previous_only
redis SET una:hmac_migrations wrong-type >/dev/null
expect_status 503 "$base_url/v1/models" -H "$auth_header"
marker_key="una:hmac_migration_marker:${api_key_id}:${current_version}"
[[ "$(redis EXISTS "$marker_key")" == '0' ]] || fail 'migration marker was written without a stream event'

# Cached SHA recovers once from SCRIPT FLUSH/NOSCRIPT.
seed_healthy_current
redis SCRIPT FLUSH >/dev/null
expect_status 200 "$base_url/v1/models" -H "$auth_header"

# Redis loss is fail-closed; after restart and reseed the gateway recovers.
compose_cmd stop redis >/dev/null
expect_status 503 "$base_url/v1/models" -H "$auth_header"
compose_cmd start redis >/dev/null
wait_redis
seed_healthy_current
expect_status 200 "$base_url/v1/models" -H "$auth_header"

logs="$(compose_cmd logs gateway)"
[[ "$logs" != *"$raw_key"* ]] || fail 'raw API key leaked into gateway logs'
[[ "$logs" != *"key=$raw_key"* ]] || fail 'query API key leaked into gateway logs'

echo 'PASS: OpenResty credential, routing, migration, NOSCRIPT, Redis outage, and fail-closed PoC checks'
