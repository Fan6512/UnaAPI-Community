#!/usr/bin/env bash
set -euo pipefail
umask 077

base=${CONSOLE_URL:-http://192.0.2.10:8080}
origin=${CONSOLE_ORIGIN:-http://192.0.2.10:8080}
email=${TEST_EMAIL:?TEST_EMAIL is required}
password=${TEST_PASSWORD:-}
if [[ -z "$password" ]]; then
  read -r -s -p '测试账号密码: ' password
  echo
fi
body=$(mktemp)
cookies=$(mktemp)
trap 'rm -f "$body" "$cookies"' EXIT

device_id=$(printf '%s' "$email" | sha256sum | cut -c1-32)
json_code() { jq -r '.code // empty' "$body"; }

status=$(curl -sS -o "$body" -w '%{http_code}' -X POST \
  -H 'Content-Type: application/json' -H "Origin: $origin" -H "X-Una-Device-ID: $device_id" \
  --data "$(jq -n --arg email "$email" '{email:$email}')" \
  "$base/api/auth/registration-code")
[[ "$status" == 202 ]] || { echo "registration-code HTTP $status code=$(json_code)" >&2; exit 1; }

code=${TEST_CODE:-}
if [[ -z "$code" ]]; then
  read -r -p '邮件中的 6 位验证码: ' code
fi
[[ "$code" =~ ^[0-9]{6}$ ]] || { echo '验证码必须是 6 位数字' >&2; exit 1; }

status=$(curl -sS -o "$body" -w '%{http_code}' -c "$cookies" -X POST \
  -H 'Content-Type: application/json' -H "Origin: $origin" -H "X-Una-Device-ID: $device_id" \
  --data "$(jq -n --arg email "$email" --arg password "$password" --arg code "$code" '{email:$email,password:$password,verification_code:$code}')" \
  "$base/api/auth/register")
[[ "$status" == 201 ]] || { echo "register HTTP $status code=$(json_code)" >&2; exit 1; }
unset code

status=$(curl -sS -o "$body" -w '%{http_code}' -X POST \
  -H 'Content-Type: application/json' -H "Origin: $origin" -H "X-Una-Device-ID: $device_id" \
  --data "$(jq -n --arg email "$email" '{email:$email}')" \
  "$base/api/auth/registration-code")
[[ "$status" == 409 && $(json_code) == EMAIL_EXISTS ]] || { echo "duplicate code request HTTP $status code=$(json_code)" >&2; exit 1; }

status=$(curl -sS -o "$body" -w '%{http_code}' -X POST \
  -H 'Content-Type: application/json' -H "Origin: $origin" -H "X-Una-Device-ID: $device_id" \
  --data "$(jq -n --arg email "$email" '{email:$email,password:"weak",verification_code:"000000"}')" \
  "$base/api/auth/register")
[[ "$status" == 409 && $(json_code) == EMAIL_EXISTS ]] || { echo "duplicate register HTTP $status code=$(json_code)" >&2; exit 1; }

status=$(curl -sS -o "$body" -w '%{http_code}' -X POST \
  -H 'Content-Type: application/json' -H "Origin: $origin" \
  --data "$(jq -n --arg email "$email" --arg password "$password" '{email:$email,password:$password}')" \
  "$base/api/auth/login")
[[ "$status" == 200 ]] || { echo "login HTTP $status code=$(json_code)" >&2; exit 1; }

echo 'AUTH_EMAIL_E2E_PASS'
