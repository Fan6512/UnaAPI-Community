#!/usr/bin/env bash
set -euo pipefail

runtime=/runtime
access_token_file="$runtime/access-token"
raw_canary_file="$runtime/raw-canaries"

fail() {
  printf 'CONTRACT_FAIL: %s\n' "$*" >&2
  exit 1
}

# PoC MySQL 使用自动生成的自签证书；runner CLI 与应用 DSN 一样仅走隔离内网明文连接。
mysqlq() {
  local database=$1 sql=$2
  MYSQL_PWD="$MYSQL_PASSWORD" mysql --skip-ssl -h "$MYSQL_HOST" -u una -N -B "$database" -e "$sql"
}

http_request() {
  local method=$1 url=$2 body=${3:-} token=${4:-}
  HTTP_BODY=$(mktemp)
  local args=(-sS -o "$HTTP_BODY" -w '%{http_code}' -X "$method" -H 'Content-Type: application/json')
  if [[ -n "$token" ]]; then
    args+=(-H "Authorization: Bearer $token")
  fi
  if [[ -n "$body" ]]; then
    args+=(--data "$body")
  fi
  HTTP_STATUS=$(curl "${args[@]}" "$url")
}

expect_status() {
  local expected=$1
  [[ "$HTTP_STATUS" == "$expected" ]] || fail "HTTP $HTTP_STATUS, expected $expected: $(cat "$HTTP_BODY")"
}

token() {
  [[ -s "$access_token_file" ]] || fail "access token state is missing"
  cat "$access_token_file"
}

state_file() {
  printf '%s/%s.json' "$runtime" "$1"
}

create_key() {
  local label=$1
  http_request POST "$BUSINESS_URL/api/v1/api-keys" "{\"name\":\"Batch E $label\"}" "$(token)"
  expect_status 202
  local id operation
  id=$(jq -er '.api_key_id' "$HTTP_BODY")
  operation=$(jq -er '.operation_id' "$HTTP_BODY")
  jq -n --arg id "$id" --arg operation "$operation" '{id:$id,operation_id:$operation}' > "$(state_file "$label")"
  chmod 600 "$(state_file "$label")"
}

key_field() {
  jq -er ".$2" "$(state_file "$1")"
}

wait_key_status() {
  local label=$1 expected=$2 deadline=$((SECONDS + 90)) id
  id=$(key_field "$label" id)
  while (( SECONDS < deadline )); do
    http_request GET "$BUSINESS_URL/api/v1/api-keys/$id" '' "$(token)"
    if [[ "$HTTP_STATUS" == 200 ]] && [[ $(jq -r '.api_key.status' "$HTTP_BODY") == "$expected" ]]; then
      if [[ "$expected" != active ]] || [[ $(jq -r '.api_key.delivery_status' "$HTTP_BODY") == ready ]]; then
        return 0
      fi
    fi
    sleep 0.25
  done
  fail "$label did not reach $expected: $(cat "$HTTP_BODY")"
}

append_raw_canary() {
  local raw=$1
  printf '%s\n' "$raw" >> "$raw_canary_file"
  chmod 600 "$raw_canary_file"
}

consume_key() {
  local label=$1 expected=$2 id
  id=$(key_field "$label" id)
  http_request POST "$BUSINESS_URL/api/v1/api-keys/$id/secret/consume" '{}' "$(token)"
  expect_status "$expected"
}

delivery_key() {
  printf 'una:api_key_delivery:v1:{%s}' "$(key_field "$1" id)"
}

scan_secret() {
  local raw=$1 body=${1#sk-} count key value
  for secret in "$raw" "$body"; do
    count=$(mysqlq unaapi "SELECT (SELECT COUNT(*) FROM api_keys WHERE LOCATE('$secret', CONCAT_WS('|',COALESCE(key_prefix,''),COALESCE(key_suffix,''),COALESCE(key_hash_secure,''),COALESCE(key_hash_lookup,''),COALESCE(last_error,''))) > 0) + (SELECT COUNT(*) FROM outbox_events WHERE LOCATE('$secret', CAST(payload AS CHAR)) > 0);")
    [[ "$count" == 0 ]] || fail "raw key material reached Una MySQL/outbox"
    if MYSQL_PWD="$MYSQL_PASSWORD" mysqldump --skip-ssl -h "$MYSQL_HOST" -u una --skip-comments --no-tablespaces unaapi 2>/dev/null | grep -Fq "$secret"; then
      fail "raw key material reached Una MySQL dump"
    fi
    if MYSQL_PWD="$MYSQL_PASSWORD" mysqldump --skip-ssl -h "$MYSQL_HOST" -u una --skip-comments --no-tablespaces \
      --ignore-table=new_api.tokens --ignore-table=new_api.una_token_provisions new_api 2>/dev/null | grep -Fq "$secret"; then
      fail "raw key material reached non-owner NewAPI tables"
    fi
    while IFS= read -r key; do
      value=$(redis-cli -u "$GATEWAY_REDIS_URL" --no-auth-warning --raw GET "$key" 2>/dev/null || true)
      [[ "$value" != *"$secret"* ]] || fail "raw key material reached gateway Redis"
    done < <(redis-cli -u "$GATEWAY_REDIS_URL" --no-auth-warning --scan 2>/dev/null)
  done
}

bootstrap() {
  mkdir -p "$runtime"
  chmod 700 "$runtime"
  local deadline=$((SECONDS + 120))
  while (( SECONDS < deadline )); do
    if curl -fsS "$BUSINESS_URL/healthz" >/dev/null && curl -fsS "$NEWAPI_URL/api/status" >/dev/null; then
      break
    fi
    sleep 0.5
  done
  curl -fsS "$BUSINESS_URL/healthz" >/dev/null || fail "Business API did not become ready"
  curl -fsS "$NEWAPI_URL/api/status" >/dev/null || fail "NewAPI did not become ready"
  http_request POST "$BUSINESS_URL/api/v1/auth/register" \
    "{\"email\":\"batch-e-poc@una.invalid\",\"password\":\"$TEST_USER_PASSWORD\"}"
  expect_status 201
  jq -er '.access_token' "$HTTP_BODY" > "$access_token_file"
  chmod 600 "$access_token_file"
  : > "$raw_canary_file"
  chmod 600 "$raw_canary_file"
}

direct_newapi_contracts() {
  local body='{"owner_user_id":1,"name":"Batch E direct","quota":1000000,"status":1}'
  local before after external raw
  before=$(mysqlq new_api 'SELECT COUNT(*) FROM tokens;')
  # 机器凭据和幂等键由 curl 的专用调用补齐，404 必须不创建。
  HTTP_STATUS=$(curl -sS -o "$HTTP_BODY" -w '%{http_code}' -X POST \
    -H 'Content-Type: application/json' -H "Authorization: Bearer $NEWAPI_MACHINE_CREDENTIAL" \
    -H 'Idempotency-Key: batch-e-missing' --data "$body" "$NEWAPI_URL/api/una/internal/tokens/recover")
  expect_status 404
  after=$(mysqlq new_api 'SELECT COUNT(*) FROM tokens;')
  [[ "$before" == "$after" ]] || fail "recover-only 404 created a token"

  HTTP_STATUS=$(curl -sS -o "$HTTP_BODY" -w '%{http_code}' -X POST \
    -H 'Content-Type: application/json' -H "Authorization: Bearer $NEWAPI_MACHINE_CREDENTIAL" \
    -H 'Idempotency-Key: batch-e-direct' --data "$body" "$NEWAPI_URL/api/una/internal/tokens")
  expect_status 201
  raw=$(jq -er '.raw_key' "$HTTP_BODY")
  external=$(jq -er '.external_id' "$HTTP_BODY")
  append_raw_canary "$raw"

  HTTP_STATUS=$(curl -sS -o "$HTTP_BODY" -w '%{http_code}' -X POST \
    -H 'Content-Type: application/json' -H "Authorization: Bearer $NEWAPI_MACHINE_CREDENTIAL" \
    -H 'Idempotency-Key: batch-e-direct' \
    --data '{"owner_user_id":1,"name":"different","quota":1000000,"status":1}' \
    "$NEWAPI_URL/api/una/internal/tokens")
  expect_status 409
  ! grep -Fq "$raw" "$HTTP_BODY" || fail "409 leaked raw key"

  mysqlq new_api "UPDATE una_token_provisions SET recoverable_until=1 WHERE idempotency_key='batch-e-direct';" >/dev/null
  HTTP_STATUS=$(curl -sS -o "$HTTP_BODY" -w '%{http_code}' -X POST \
    -H 'Content-Type: application/json' -H "Authorization: Bearer $NEWAPI_MACHINE_CREDENTIAL" \
    -H 'Idempotency-Key: batch-e-direct' --data "$body" "$NEWAPI_URL/api/una/internal/tokens/recover")
  expect_status 410
  [[ $(jq -er '.external_id' "$HTTP_BODY") == "$external" ]] || fail "410 external id mismatch"
  [[ $(jq -r 'has("raw_key")' "$HTTP_BODY") == false ]] || fail "410 returned raw key"

  HTTP_STATUS=$(curl -sS -o "$HTTP_BODY" -w '%{http_code}' -X POST \
    -H "Authorization: Bearer $NEWAPI_MACHINE_CREDENTIAL" \
    "$NEWAPI_URL/api/una/internal/tokens/$external/disable")
  expect_status 200
  scan_secret "$raw"
}

core() {
  local pttl_before pttl_after raw id operation external lookup version value token_count

  create_key core-consume
  wait_key_status core-consume active
  pttl_before=$(redis-cli -u "$DELIVERY_REDIS_URL" --no-auth-warning PTTL "$(delivery_key core-consume)")
  (( pttl_before > 0 && pttl_before <= 900000 )) || fail "initial delivery TTL is $pttl_before"
  consume_key core-consume 200
  raw=$(jq -er '.key' "$HTTP_BODY")
  [[ "$raw" == sk-una-* ]] || fail "unexpected raw key prefix"
  append_raw_canary "$raw"
  consume_key core-consume 409
  scan_secret "$raw"

  create_key recovery
  wait_key_status recovery active
  pttl_before=$(redis-cli -u "$DELIVERY_REDIS_URL" --no-auth-warning PTTL "$(delivery_key recovery)")
  sleep 2
  redis-cli -u "$DELIVERY_REDIS_URL" --no-auth-warning DEL "$(delivery_key recovery)" >/dev/null
  consume_key recovery 202
  local deadline=$((SECONDS + 60))
  while (( SECONDS < deadline )); do
    if [[ $(redis-cli -u "$DELIVERY_REDIS_URL" --no-auth-warning EXISTS "$(delivery_key recovery)") == 1 ]]; then break; fi
    sleep 0.25
  done
  pttl_after=$(redis-cli -u "$DELIVERY_REDIS_URL" --no-auth-warning PTTL "$(delivery_key recovery)")
  (( pttl_after > 0 && pttl_after < pttl_before )) || fail "recovery extended TTL: before=$pttl_before after=$pttl_after"
  consume_key recovery 200
  raw=$(jq -er '.key' "$HTTP_BODY")
  append_raw_canary "$raw"
  scan_secret "$raw"

  create_key revoke-active
  wait_key_status revoke-active active
  id=$(key_field revoke-active id)
  http_request DELETE "$BUSINESS_URL/api/v1/api-keys/$id" '{}' "$(token)"
  expect_status 202
  wait_key_status revoke-active revoked
  read -r version lookup external < <(mysqlq unaapi "SELECT hmac_version,key_hash_lookup,newapi_token_id FROM api_keys WHERE id='$id';")
  value=$(redis-cli -u "$GATEWAY_REDIS_URL" --no-auth-warning --raw GET "una:{apikey}:lookup:$version:$lookup")
  [[ "$value" == *'"status":"revoked"'* ]] || fail "gateway tombstone missing"
  [[ $(mysqlq new_api "SELECT status FROM tokens WHERE id=$external;") == 2 ]] || fail "NewAPI token was not disabled"

  create_key worker-410
  wait_key_status worker-410 active
  id=$(key_field worker-410 id)
  operation=$(key_field worker-410 operation_id)
  external=$(mysqlq unaapi "SELECT newapi_token_id FROM api_keys WHERE id='$id';")
  token_count=$(mysqlq new_api "SELECT COUNT(*) FROM tokens WHERE id=$external;")
  redis-cli -u "$DELIVERY_REDIS_URL" --no-auth-warning DEL "$(delivery_key worker-410)" >/dev/null
  mysqlq new_api "UPDATE una_token_provisions SET recoverable_until=1 WHERE idempotency_key='$operation';" >/dev/null
  consume_key worker-410 202
  wait_key_status worker-410 revoked
  [[ $(mysqlq new_api "SELECT COUNT(*) FROM tokens WHERE id=$external;") == "$token_count" ]] || fail "410 created a second token"

  direct_newapi_contracts
  jq -n \
    --arg initial_ttl_ms "$pttl_before" \
    --arg recovered_ttl_ms "$pttl_after" \
    '{contract:"api-key-batch-e.v1",create_consume_replay:"pass",delivery_recovery:"pass",revoke:"pass",recover_only_404:"pass",conflict_409:"pass",expired_410:"pass",worker_410_revoke:"pass",initial_ttl_ms:($initial_ttl_ms|tonumber),recovered_ttl_ms:($recovered_ttl_ms|tonumber)}' \
    > "$runtime/core-evidence.json"
}

revoke_pending() {
  local label=$1 id
  id=$(key_field "$label" id)
  http_request DELETE "$BUSINESS_URL/api/v1/api-keys/$id" '{}' "$(token)"
  expect_status 202
}

assert_no_remote_provision() {
  local label=$1 operation
  wait_key_status "$label" revoked
  operation=$(key_field "$label" operation_id)
  [[ $(mysqlq new_api "SELECT COUNT(*) FROM una_token_provisions WHERE idempotency_key='$operation';") == 0 ]] \
    || fail "cancelled pending key created a NewAPI token"
}

assert_retry_active() {
  local label=$1 id attempts
  wait_key_status "$label" active
  id=$(key_field "$label" id)
  attempts=$(mysqlq unaapi "SELECT attempts FROM outbox_events WHERE aggregate_id='$id' AND event_type='api_key.provision.requested.v1' ORDER BY created_at DESC LIMIT 1;")
  (( attempts >= 2 )) || fail "NewAPI outage did not produce a retried provision event"
}

case ${1:-} in
  bootstrap) bootstrap ;;
  core) core ;;
  create) create_key "${2:?label required}" ;;
  revoke) revoke_pending "${2:?label required}" ;;
  wait-active) wait_key_status "${2:?label required}" active ;;
  assert-no-remote-provision) assert_no_remote_provision "${2:?label required}" ;;
  assert-retry-active) assert_retry_active "${2:?label required}" ;;
  *) fail "unknown mode: ${1:-}" ;;
esac
