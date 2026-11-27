#!/usr/bin/env bash
# P7-5：真实 MySQL 8.4 资源测试门禁。
#
# 必需用例清单来自 scripts/ci/resource-tests.json（单一事实来源）。每个用例：
#   1. 使用独立的可丢弃 schema；
#   2. 复用 cmd/migrate 与原始 SQL migrations 初始化结构；
#   3. 以精确测试名 + -count=1 -json -timeout 执行，MYSQL_TEST_DSN 指向该 schema；
#   4. 由 check-resource-tests.mjs 校验 go test -json 证据与进程退出码。
# 任何用例 SKIP、零匹配、超时或失败都会让脚本以非零码退出。
set -uo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
SERVICE_DIR="$REPO_ROOT/services/business-api"
CHECKER="$SCRIPT_DIR/check-resource-tests.mjs"
TEST_TIMEOUT="${P75_MYSQL_TEST_TIMEOUT:-6m}"

: "${MYSQL_HOST:?MYSQL_HOST is required (real MySQL 8.4 instance for P7-5)}"
: "${MYSQL_PORT:?MYSQL_PORT is required (real MySQL 8.4 instance for P7-5)}"
: "${MYSQL_ROOT_PASSWORD:?MYSQL_ROOT_PASSWORD is required (real MySQL 8.4 instance for P7-5)}"

LOG_DIR="${P75_LOG_DIR:-${RUNNER_TEMP:-$(mktemp -d)}/p75-mysql}"
mkdir -p "$LOG_DIR"

# 资源可达性检查：不可达必须立即失败，不能启动测试后靠 SKIP 放行。
if ! timeout 10 bash -c "exec 3<>/dev/tcp/${MYSQL_HOST}/${MYSQL_PORT}" 2>/dev/null; then
  echo "::error::MySQL is not reachable at ${MYSQL_HOST}:${MYSQL_PORT}"
  exit 1
fi

if ! command -v docker >/dev/null 2>&1; then
  echo "::error::docker is required to provision disposable MySQL schemas"
  exit 1
fi

mysql_exec() {
  docker run --rm --network host \
    -e MYSQL_PWD="$MYSQL_ROOT_PASSWORD" \
    mysql:8.4 mysql --protocol=TCP --default-character-set=utf8mb4 \
    -h "$MYSQL_HOST" -P "$MYSQL_PORT" -uroot -e "$1"
}

plan="$(node "$CHECKER" --plan mysql)" || {
  echo "::error::failed to read the MySQL resource-test registry"
  exit 1
}

create_sql=""
while IFS='|' read -r pkg test tags slug database; do
  [ -n "$pkg" ] || continue
  create_sql+="CREATE DATABASE IF NOT EXISTS \`${database}\` CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci;"
done <<< "$plan"

echo "::group::provision disposable MySQL schemas"
if ! mysql_exec "$create_sql"; then
  echo "::error::failed to create disposable MySQL schemas"
  exit 1
fi
echo "$create_sql"
echo "::endgroup::"

cd "$SERVICE_DIR" || exit 1
if ! go build -o "$LOG_DIR/migrate" ./cmd/migrate; then
  echo "::error::failed to build cmd/migrate"
  exit 1
fi

while IFS='|' read -r pkg test tags slug database; do
  [ -n "$pkg" ] || continue
  echo "::group::mysql ${pkg}::${test} (schema ${database})"
  base_dsn="root:${MYSQL_ROOT_PASSWORD}@tcp(${MYSQL_HOST}:${MYSQL_PORT})/${database}"

  if MYSQL_DSN="${base_dsn}?parseTime=true&multiStatements=true&charset=utf8mb4&loc=UTC" \
    "$LOG_DIR/migrate" -dir "$SERVICE_DIR/migrations" > "$LOG_DIR/${slug}.migrate.log" 2>&1; then
    echo "schema ready: ${database}"
  else
    echo "::error::migration failed for schema ${database}"
    tail -n 20 "$LOG_DIR/${slug}.migrate.log"
    printf '1\n' > "$LOG_DIR/${slug}.exit"
    echo "::endgroup::"
    continue
  fi

  cmd=(go test "./${pkg}" -run "^${test}\$" -count=1 -json -timeout "$TEST_TIMEOUT")
  if [ -n "$tags" ]; then
    cmd+=(-tags "$tags")
  fi
  MYSQL_TEST_DSN="${base_dsn}?parseTime=true&charset=utf8mb4&loc=UTC&time_zone=%27%2B00%3A00%27" \
    "${cmd[@]}" > "$LOG_DIR/${slug}.jsonl" 2> "$LOG_DIR/${slug}.stderr.log"
  rc=$?
  printf '%s\n' "$rc" > "$LOG_DIR/${slug}.exit"
  echo "${pkg}::${test} exit=${rc}"
  if [ "$rc" -ne 0 ]; then
    echo "::error::${test} exited ${rc}"
    sed -n '1,40p' "$LOG_DIR/${slug}.stderr.log"
  fi
  echo "::endgroup::"
done <<< "$plan"

echo "::group::resource gate summary"
node "$CHECKER" --resource mysql --dir "$LOG_DIR"
status=$?
echo "::endgroup::"

if [ "$status" -ne 0 ]; then
  echo "::error::MySQL resource gate failed; SKIP is not accepted as success"
fi
exit "$status"
