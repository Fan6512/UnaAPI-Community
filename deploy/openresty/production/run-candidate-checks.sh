#!/usr/bin/env bash
set -Eeuo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
compose_file="$root/docker-compose.gateway.yml"
project="${COMPOSE_PROJECT_NAME:-unaapi-gateway-candidate-check}"
network="${UNAAPI_INTERNAL_NETWORK:-unaapi-gateway-candidate-newapi}"
gateway_url="${UNA_GATEWAY_URL:-http://127.0.0.1:${UNA_GATEWAY_BIND_PORT:-18081}}"
redis_url_port="${UNA_REDIS_PROXY_BIND_PORT:-16379}"
raw_key="${UNA_GATEWAY_TEST_KEY:-sk-una-poc-secret-that-is-long-enough}"
current_secret="${UNAAPI_KEY_HMAC_SECRET:-0123456789abcdef0123456789abcdef}"
current_version="${UNAAPI_KEY_HMAC_VERSION:-v1}"
user_id="0123456789abcdef0123456789abcdef"
api_key_id="abcdef0123456789abcdef0123456789"
tmp_dir=""
fake_newapi=""
network_created=0

log() { printf '[UnaAPI 网关候选验收] %s\n' "$*"; }
fail() { log "失败：$*" >&2; exit 1; }

compose_cmd() {
  docker compose -p "$project" --env-file "$tmp_dir/env" -f "$compose_file" "$@"
}

cleanup() {
  set +e
  if [[ "${KEEP_GATEWAY_CHECK:-0}" != "1" ]]; then
    compose_cmd down -v --remove-orphans >/dev/null 2>&1 || true
    [[ -n "$fake_newapi" ]] && docker rm -f "$fake_newapi" >/dev/null 2>&1 || true
    if [[ "$network_created" == "1" ]]; then
      docker network rm "$network" >/dev/null 2>&1 || true
    fi
    [[ -n "$tmp_dir" && "$tmp_dir" == /tmp/unaapi-gateway-check.* ]] && rm -rf "$tmp_dir"
  else
    log "KEEP_GATEWAY_CHECK=1，保留 Compose project：$project"
  fi
}
trap cleanup EXIT

require_command() { command -v "$1" >/dev/null 2>&1 || fail "缺少命令：$1"; }
for command_name in docker curl openssl awk sed; do require_command "$command_name"; done
docker compose version >/dev/null 2>&1 || fail "缺少 docker compose plugin"

case "$raw_key" in sk-una-*) ;;
  *) fail "UNA_GATEWAY_TEST_KEY 必须使用 sk-una- 前缀" ;;
esac
[[ "${#current_secret}" -ge 32 ]] || fail "UNAAPI_KEY_HMAC_SECRET 至少 32 字节"
[[ "$current_version" =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ ]] || fail "UNAAPI_KEY_HMAC_VERSION 格式无效"

tmp_dir="$(mktemp -d /tmp/unaapi-gateway-check.XXXXXX)"
secret_file="$tmp_dir/redis-password"
printf '%s\n' "${REDIS_TEST_PASSWORD:-0123456789abcdef0123456789abcdef}" > "$secret_file"
chmod 600 "$secret_file"

if ! docker network inspect "$network" >/dev/null 2>&1; then
  docker network create "$network" >/dev/null
  network_created=1
fi

fake_newapi="unaapi-fake-newapi-${project}"
docker rm -f "$fake_newapi" >/dev/null 2>&1 || true
docker run -d \
  --name "$fake_newapi" \
  --network "$network" \
  --network-alias newapi \
  -v "$root/../tests/fake-newapi.conf:/etc/nginx/conf.d/default.conf:ro" \
  "${NEWAPI_FAKE_IMAGE:-nginx:1.27-alpine}" >/dev/null

cat > "$tmp_dir/env" <<EOF
COMPOSE_PROJECT_NAME=$project
REDIS_PASSWORD_FILE=$secret_file
UNAAPI_INTERNAL_NETWORK=$network
UNA_GATEWAY_BIND_PORT=${UNA_GATEWAY_BIND_PORT:-18081}
UNA_REDIS_PROXY_BIND_PORT=$redis_url_port
UNAAPI_KEY_HMAC_SECRET=$current_secret
UNAAPI_KEY_HMAC_VERSION=$current_version
REDIS_API_KEY_PREFIX=una:{apikey}:lookup:
UNA_GATEWAY_IP_RATE_LIMIT=${UNA_GATEWAY_IP_RATE_LIMIT:-60000}
UNA_GATEWAY_KEY_RATE_LIMIT=${UNA_GATEWAY_KEY_RATE_LIMIT:-60000}
UNA_GATEWAY_GLOBAL_CONCURRENCY_LIMIT=${UNA_GATEWAY_GLOBAL_CONCURRENCY_LIMIT:-256}
UNA_GATEWAY_KEY_CONCURRENCY_LIMIT=${UNA_GATEWAY_KEY_CONCURRENCY_LIMIT:-64}
EOF

compose_cmd down -v --remove-orphans >/dev/null 2>&1 || true
compose_cmd config >/dev/null
compose_cmd up -d --build

wait_for_http() {
  local url="$1" expected="$2" attempt status
  status="000"
  for attempt in $(seq 1 60); do
    status="$(curl --silent --output /dev/null --write-out '%{http_code}' --max-time 2 "$url" || true)"
    [[ "$status" == "$expected" ]] && return
    sleep 1
  done
  fail "$url 未返回期望 HTTP $expected，最后状态 $status"
}

wait_for_http_with_auth() {
  local url="$1" expected="$2" attempt status
  status="000"
  for attempt in $(seq 1 60); do
    status="$(curl --silent --output /dev/null --write-out '%{http_code}' --max-time 2 "$url" -H "Authorization: Bearer $raw_key" || true)"
    [[ "$status" == "$expected" ]] && return
    sleep 1
  done
  fail "$url 携带有效格式 Key 时未返回期望 HTTP $expected，最后状态 $status"
}

redis_cli() {
  docker run --rm --network "${project}_gateway_backend" "${REDIS_CLI_IMAGE:-${REDIS_IMAGE:-redis:7.4-alpine}}" redis-cli -h haproxy -p 6379 -a "$(cat "$secret_file")" --no-auth-warning "$@"
}

hmac_hex() {
  printf '%s' "$2" | openssl dgst -sha256 -hmac "$1" | awk '{print $NF}'
}

seed_gateway_cache() {
  local current_hash lookup
  current_hash="$(hmac_hex "$current_secret" "$raw_key")"
  lookup="{\"api_key_id\":\"$api_key_id\",\"user_id\":\"$user_id\",\"status\":\"active\"}"
  redis_cli FLUSHDB >/dev/null
  redis_cli SET una:gateway_cache:epoch 1 >/dev/null
  redis_cli SET una:gateway_cache:ready ready >/dev/null
  redis_cli SET "una:{apikey}:lookup:${current_version}:${current_hash}" "$lookup" >/dev/null
  redis_cli HSET "una:user_status:$user_id" user_id "$user_id" status active provisioning_status ready version 1 >/dev/null
  redis_cli HSET "una:wallet_balance:$user_id" user_id "$user_id" wallet_id "$user_id" balance 1.0000 freeze_balance 0.0000 version 1 >/dev/null
}

wait_for_http "$gateway_url/v1/models" "401"
wait_for_http_with_auth "$gateway_url/v1/models" "503"
seed_gateway_cache
wait_for_http "$gateway_url/v1/models" "401"

status="$(curl --silent --output /dev/null --write-out '%{http_code}' --max-time 5 "$gateway_url/v1/models" -H "Authorization: Bearer $raw_key")"
[[ "$status" == "200" || "$status" == "404" ]] || fail "有效 Key 未通过网关，HTTP $status"

status="$(curl --silent --output /dev/null --write-out '%{http_code}' --max-time 5 "$gateway_url/api/log" -H "Authorization: Bearer $raw_key")"
[[ "$status" == "404" ]] || fail "/api/log 必须保持 404，实际 HTTP $status"

log "停止 Redis master，检查 Sentinel/HAProxy 切主期间网关不 fail-open"
compose_cmd stop redis-master >/dev/null
sleep "${GATEWAY_FAILOVER_WAIT_SECONDS:-12}"
status="$(curl --silent --output /dev/null --write-out '%{http_code}' --max-time 5 "$gateway_url/v1/models" -H "Authorization: Bearer $raw_key" || true)"
role="$(redis_cli INFO replication 2>/dev/null | tr -d '\r' | awk -F: '/^role:/ {print $2}' || true)"
[[ "$status" != "200" || "$role" == "master" ]] || fail "切主状态不明确时出现放行"
compose_cmd start redis-master >/dev/null

if [[ "${RUN_K6:-0}" == "1" ]]; then
  log "执行 k6 smoke 压测；正式 P99 证据请分别设置 VUS=100/500/1000"
  # k6 镜像允许通过 K6_IMAGE 覆盖，便于在国内服务器使用镜像代理。
  docker run --rm -i --network host -e GATEWAY_URL="$gateway_url" -e GATEWAY_KEY="$raw_key" -e VUS="${VUS:-100}" -e DURATION="${DURATION:-30s}" "${K6_IMAGE:-grafana/k6:0.52.0}" run --summary-trend-stats "avg,min,med,max,p(90),p(95),p(99)" - <<'K6'
import http from 'k6/http';
import { check } from 'k6';
http.setResponseCallback(http.expectedStatuses(200, 404, 429, 502, 503, 504));
export const options = {
  vus: Number(__ENV.VUS || 100),
  duration: __ENV.DURATION || '30s',
  thresholds: {
    http_req_failed: ['rate<0.05'],
    http_req_duration: ['p(99)<2000'],
  },
};
export default function () {
  const res = http.get(`${__ENV.GATEWAY_URL}/v1/models`, {
    headers: { Authorization: `Bearer ${__ENV.GATEWAY_KEY}` },
    timeout: '5s',
  });
  check(res, { 'gateway did not fail open': (r) => [200, 404, 429, 502, 503, 504].includes(r.status) });
}
K6
fi

log "候选栈基础验收通过：配置可展开、ready 门、/api 隔离、有效 Key、Redis 切主 fail-closed 已检查"
