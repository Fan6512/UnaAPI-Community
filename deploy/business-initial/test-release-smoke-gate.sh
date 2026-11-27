#!/usr/bin/env bash
set -Eeuo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
installer="$root/deploy/business-initial/install-release.sh"
compose="$root/deploy/business-initial/docker-compose.yml"
readme="$root/deploy/business-initial/README.md"

grep -Fq 'profiles: [smoke]' "$compose"
grep -Fq './smoke.sh:/ops/smoke.sh:ro' "$compose"
grep -Fq 'smoke-user-email' "$compose"
grep -Fq 'smoke-user-password' "$compose"
grep -Fq 'compose --profile smoke run --rm smoke' "$installer"
grep -Fq 'smoke-result.json' "$installer"

smoke_line=$(grep -n 'compose --profile smoke run --rm smoke' "$installer" | cut -d: -f1)
current_line=$(grep -n 'ln -sfn "$release_dir" "$root/current"' "$installer" | cut -d: -f1)
[[ "$smoke_line" =~ ^[0-9]+$ && "$current_line" =~ ^[0-9]+$ && "$smoke_line" -lt "$current_line" ]] || {
  echo 'smoke 必须在 current 切换前执行' >&2
  exit 1
}

grep -Fq 'SMOKE_USER_EMAIL_FILE=$secrets/smoke-user-email' "$installer"
grep -Fq 'SMOKE_USER_PASSWORD_FILE=$secrets/smoke-user-password' "$installer"
grep -Fq '发布 smoke 失败' "$installer"
grep -Fq 'smoke-result.json' "$readme"
grep -Fq 'auth-email-smoke.sh' "$readme"

echo 'RELEASE_SMOKE_GATE_PASS'
