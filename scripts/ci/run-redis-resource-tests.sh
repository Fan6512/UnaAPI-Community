#!/usr/bin/env bash
# P7-5：真实 Redis 7 资源测试门禁。
#
# 必需用例清单来自 scripts/ci/resource-tests.json（单一事实来源）。测试使用专属
# 一次性实例，不复用业务缓存；限流用例落在 db 0，鉴权用例落在 db 1，运行前校验
# 两个库均为空，避免固定测试键被其他运行的残留状态影响。
set -uo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
SERVICE_DIR="$REPO_ROOT/services/business-api"
CHECKER="$SCRIPT_DIR/check-resource-tests.mjs"
TEST_TIMEOUT="${P75_REDIS_TEST_TIMEOUT:-3m}"

: "${REDIS_HOST:?REDIS_HOST is required (real Redis 7 instance for P7-5)}"
: "${REDIS_PORT:?REDIS_PORT is required (real Redis 7 instance for P7-5)}"

LOG_DIR="${P75_LOG_DIR:-${RUNNER_TEMP:-$(mktemp -d)}/p75-redis}"
mkdir -p "$LOG_DIR"

if ! timeout 10 bash -c "exec 3<>/dev/tcp/${REDIS_HOST}/${REDIS_PORT}" 2>/dev/null; then
  echo "::error::Redis is not reachable at ${REDIS_HOST}:${REDIS_PORT}"
  exit 1
fi

if ! command -v docker >/dev/null 2>&1; then
  echo "::error::docker is required to inspect the disposable Redis instance"
  exit 1
fi

redis_exec() {
  docker run --rm --network host redis:7 \
    redis-cli -h "$REDIS_HOST" -p "$REDIS_PORT" "$@"
}

echo "::group::verify disposable Redis instance is empty"
for db in 0 1; do
  size="$(redis_exec -n "$db" DBSIZE | tr -d '\r')"
  if [ "$size" != "0" ]; then
    echo "::error::Redis db ${db} already holds ${size} keys; P7-5 requires a dedicated instance"
    exit 1
  fi
  echo "db ${db}: DBSIZE=${size}"
done
echo "::endgroup::"

cd "$SERVICE_DIR" || exit 1

plan="$(node "$CHECKER" --plan redis)" || {
  echo "::error::failed to read the Redis resource-test registry"
  exit 1
}

while IFS='|' read -r pkg test tags slug database; do
  [ -n "$pkg" ] || continue
  echo "::group::redis ${pkg}::${test}"

  env_args=()
  case "$test" in
    TestFixedWindowRealRedis)
      env_args=("REDIS_TEST_ADDR=${REDIS_HOST}:${REDIS_PORT}")
      ;;
    TestRedisIntegrationRotationAndReuseDetection)
      env_args=("UNA_TEST_REDIS_URL=redis://${REDIS_HOST}:${REDIS_PORT}/1")
      ;;
    *)
      echo "::error::no Redis connection variable mapping registered for ${test}"
      printf '1\n' > "$LOG_DIR/${slug}.exit"
      echo "::endgroup::"
      continue
      ;;
  esac

  cmd=(go test "./${pkg}" -run "^${test}\$" -count=1 -json -timeout "$TEST_TIMEOUT")
  if [ -n "$tags" ]; then
    cmd+=(-tags "$tags")
  fi
  env "${env_args[@]}" "${cmd[@]}" > "$LOG_DIR/${slug}.jsonl" 2> "$LOG_DIR/${slug}.stderr.log"
  rc=$?
  printf '%s\n' "$rc" > "$LOG_DIR/${slug}.exit"
  echo "${pkg}::${test} exit=${rc} env=${env_args[*]}"
  if [ "$rc" -ne 0 ]; then
    echo "::error::${test} exited ${rc}"
    sed -n '1,40p' "$LOG_DIR/${slug}.stderr.log"
  fi
  echo "::endgroup::"
done <<< "$plan"

echo "::group::resource gate summary"
node "$CHECKER" --resource redis --dir "$LOG_DIR"
status=$?
echo "::endgroup::"

if [ "$status" -ne 0 ]; then
  echo "::error::Redis resource gate failed; SKIP is not accepted as success"
fi
exit "$status"
