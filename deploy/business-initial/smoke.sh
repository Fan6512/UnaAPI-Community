#!/usr/bin/env bash
set -Eeuo pipefail
umask 077

console=${CONSOLE_URL:?}
origin=${CONSOLE_ORIGIN:?}
admin=${ADMIN_URL:?}
admin_origin=${ADMIN_ORIGIN:?}
business=${BUSINESS_URL:?}
newapi=${NEWAPI_URL:?}
email=$(tr -d '\r\n' < "${SMOKE_USER_EMAIL_FILE:?}")
password=$(tr -d '\r\n' < "${SMOKE_USER_PASSWORD_FILE:?}")
body=$(mktemp)
cookies=$(mktemp)
admin_cookies=$(mktemp)
trap 'rm -f "$body" "$cookies" "$admin_cookies"' EXIT

wait_url() {
  local url=$1 deadline=$((SECONDS + 180))
  while (( SECONDS < deadline )); do
    if curl -fsS "$url" >/dev/null; then return 0; fi
    sleep 2
  done
  curl -fsS "$url" >/dev/null
}

assert_code() {
  local expected=$1
  [[ $(jq -r '.code // empty' "$body") == "$expected" ]] || {
    echo "业务码不符合预期：$expected" >&2
    exit 1
  }
}

wait_url "$business/healthz"
wait_url "$newapi/api/status"
wait_url "$console/login"
wait_url "$admin/admin/login"

# 管理端必须默认拒绝匿名会话；该检查不需要管理员明文凭据。
status=$(curl -sS -o "$body" -w '%{http_code}' "$admin/admin/api/auth/me")
[[ "$status" == 401 ]] || { echo "管理端匿名会话 HTTP $status" >&2; exit 1; }
assert_code INVALID_ADMIN_SESSION

# 首次 bootstrap 时仅验证初始口令进入强制改密阶段，不消费口令、不生成 TOTP。
if [[ "${ADMIN_BOOTSTRAP_EXPECTED:-false}" == true ]]; then
  admin_email=$(tr -d '\r\n' < "${ADMIN_BOOTSTRAP_EMAIL_FILE:?}")
  admin_password=$(tr -d '\r\n' < "${ADMIN_BOOTSTRAP_PASSWORD_FILE:?}")
  status=$(curl -sS -o "$body" -w '%{http_code}' -c "$admin_cookies" -X POST \
    -H 'Content-Type: application/json' -H "Origin: $admin_origin" \
    --data "$(jq -n --arg email "$admin_email" --arg password "$admin_password" '{email:$email,password:$password}')" \
    "$admin/admin/api/auth/login")
  unset admin_email admin_password
  [[ "$status" == 200 ]] || { echo "管理员 bootstrap 登录 HTTP $status" >&2; exit 1; }
  [[ $(jq -r '.stage // empty' "$body") == password_change ]] || { echo '管理员未进入强制改密阶段' >&2; exit 1; }
fi

# 弱密码必须在进入邮件发送和注册风控之前返回稳定中文业务码。
contract_email="deploy-contract-$(date +%s)@example.com"
status=$(curl -sS -o "$body" -w '%{http_code}' -X POST \
  -H 'Content-Type: application/json' -H "Origin: $origin" \
  --data "$(jq -n --arg email "$contract_email" '{email:$email,password:"password"}')" \
  "$console/api/auth/register")
[[ "$status" == 400 ]] || { echo "弱密码 HTTP $status" >&2; exit 1; }
assert_code PASSWORD_POLICY_VIOLATION

status=$(curl -sS -o "$body" -w '%{http_code}' -c "$cookies" -X POST \
  -H 'Content-Type: application/json' -H "Origin: $origin" \
  --data "$(jq -n --arg email "$email" --arg password "$password" '{email:$email,password:$password}')" \
  "$console/api/auth/login")
[[ "$status" == 200 ]] || { echo "用户登录 HTTP $status" >&2; exit 1; }

status=$(curl -sS -o "$body" -w '%{http_code}' -b "$cookies" -X POST \
  -H 'Content-Type: application/json' -H "Origin: $origin" \
  --data '{"name":"Auth deployment smoke"}' "$console/api/keys")
[[ "$status" == 202 ]] || { echo "创建密钥 HTTP $status" >&2; exit 1; }
key_id=$(jq -er '.api_key_id' "$body")

deadline=$((SECONDS + 120))
while (( SECONDS < deadline )); do
  status=$(curl -sS -o "$body" -w '%{http_code}' -b "$cookies" "$console/api/keys/$key_id")
  if [[ "$status" == 200 ]] && [[ $(jq -r '.api_key.status' "$body") == active ]] && [[ $(jq -r '.api_key.delivery_status' "$body") == ready ]]; then
    break
  fi
  sleep 1
done
[[ $(jq -r '.api_key.status' "$body") == active ]] || { echo '密钥未进入 active' >&2; exit 1; }

status=$(curl -sS -o "$body" -w '%{http_code}' -b "$cookies" -X POST -H "Origin: $origin" "$console/api/keys/$key_id/consume")
[[ "$status" == 200 ]] || { echo "领取密钥 HTTP $status" >&2; exit 1; }
raw=$(jq -er '.key' "$body")
[[ "$raw" == sk-una-* ]] || { echo '领取结果格式无效' >&2; exit 1; }
unset raw
: > "$body"

status=$(curl -sS -o "$body" -w '%{http_code}' -b "$cookies" -X DELETE -H "Origin: $origin" "$console/api/keys/$key_id")
[[ "$status" == 202 ]] || { echo "撤销密钥 HTTP $status" >&2; exit 1; }

deadline=$((SECONDS + 120))
while (( SECONDS < deadline )); do
  status=$(curl -sS -o "$body" -w '%{http_code}' -b "$cookies" "$console/api/keys/$key_id")
  if [[ "$status" == 200 ]] && [[ $(jq -r '.api_key.status' "$body") == revoked ]]; then
    echo 'INITIAL_BUSINESS_SMOKE_PASS'
    exit 0
  fi
  sleep 1
done
echo '密钥未进入 revoked' >&2
exit 1
