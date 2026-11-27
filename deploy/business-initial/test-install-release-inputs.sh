#!/usr/bin/env bash
set -Eeuo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
installer="$root/deploy/business-initial/install-release.sh"
readme="$root/deploy/business-initial/README.md"
setup="$root/NEW_DEVICE_SETUP.md"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

test -x "$installer" || { echo 'install-release.sh 必须可执行' >&2; exit 1; }

# 发布器必须拒绝缺少第四个 NewAPI Git bundle 参数的旧三参数调用。
if bash "$installer" release "$tmp/source.tar.gz" 0123456789abcdef0123456789abcdef01234567 >"$tmp/old-command.out" 2>&1; then
  echo '旧三参数发布命令不应通过' >&2
  exit 1
fi
grep -Fq 'NewAPI source bundle required' "$tmp/old-command.out"

# 离线 bundle 契约：Git bundle 可 clone，且 clone 中保留被指定的提交。
git init -q "$tmp/source"
git -C "$tmp/source" config user.name 'UnaAPI verifier'
git -C "$tmp/source" config user.email 'verifier@unaapi.invalid'
printf 'bundle validation\n' > "$tmp/source/README"
git -C "$tmp/source" add README
git -C "$tmp/source" commit -qm 'test: create bundle fixture'
commit=$(git -C "$tmp/source" rev-parse HEAD)
git -C "$tmp/source" bundle create "$tmp/newapi.bundle" HEAD
git clone -q "$tmp/newapi.bundle" "$tmp/clone"
[[ "$(git -C "$tmp/clone" rev-parse HEAD)" == "$commit" ]]

# 文档必须公开完整四参数契约，并声明固定 bundle 的 SHA-256 审核边界。
grep -Fq '<40位提交哈希> /tmp/new-api-7c28993f.bundle' "$readme"
grep -Fq '8d36724f3a860c9c04a1e8976507b86c4b5ef9bc9eaeb60c8bde6d19e047a87e' "$readme"
grep -Fq -- '--verify-inputs' "$readme"
grep -Fq 'new-api-7c28993f.bundle' "$setup"

echo 'INSTALL_RELEASE_INPUTS_PASS'
