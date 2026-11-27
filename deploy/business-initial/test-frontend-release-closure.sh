#!/usr/bin/env bash
set -Eeuo pipefail

root=${REPO_ROOT:-$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)}
cd "$root"

frontend_files=(
  apps/admin/app/globals.css
  apps/console/app/globals.css
  apps/console/app/una-light.css
  apps/site/app/globals.css
  apps/site/public/legal/legal.css
)
for file in "${frontend_files[@]}"; do
  [[ -f "$file" ]] || { echo "缺少前端样式文件：$file" >&2; exit 1; }
  if grep -Eiq 'googleapis|gstatic|fonts[.]google|IBM Plex Sans|JetBrains Mono' "$file"; then
    echo "前端样式仍包含远程字体或旧字体族：$file" >&2
    exit 1
  fi
done

grep -Eq '^out/[[:space:]]*$' .gitignore
if git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
  if git ls-files --error-unmatch apps/site/out >/dev/null 2>&1; then
    echo 'apps/site/out 不得被 Git 跟踪' >&2
    exit 1
  fi
fi

echo 'FRONTEND_RELEASE_CLOSURE_PASS'
