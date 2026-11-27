#!/usr/bin/env bash
set -Eeuo pipefail

root=${REPO_ROOT:-$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)}
cd "$root"

if [[ -f .gitignore ]]; then
  grep -Eq '^out/[[:space:]]*$' .gitignore
fi
if git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
  if git ls-files --error-unmatch apps/site/out >/dev/null 2>&1; then
    echo 'apps/site/out 不得被 Git 跟踪' >&2
    exit 1
  fi
fi
grep -Fq 'apps/site/app/page.tsx' apps/site/README.md
grep -Fq 'pnpm run build:site' apps/site/README.md
grep -Fq 'output: "export"' apps/site/next.config.mjs

if git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
  archive=$(mktemp)
  listing=$(mktemp)
  trap 'rm -f "$archive" "$listing"' EXIT
  git archive --format=tar --output="$archive" HEAD
  tar -tf "$archive" > "$listing"
  if grep -Eq '(^|/)apps/site/out(/|$)' "$listing"; then
    echo '源码归档不应包含 apps/site/out' >&2
    exit 1
  fi
  grep -Fxq 'apps/site/app/page.tsx' "$listing"
  grep -Fxq 'apps/site/next.config.mjs' "$listing"
else
  [[ ! -e apps/site/out ]]
  [[ -f apps/site/app/page.tsx ]]
  [[ -f apps/site/next.config.mjs ]]
fi

echo 'SITE_ARTIFACT_BOUNDARY_PASS'
