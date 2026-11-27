#!/usr/bin/env bash
set -euo pipefail
umask 077

url=${NEWAPI_URL:?}
username=${NEWAPI_ROOT_USERNAME:?}
password_file=${NEWAPI_ROOT_PASSWORD_FILE:?}
password=$(cat "$password_file")
body=$(mktemp)
trap 'rm -f "$body"' EXIT

deadline=$((SECONDS + 180))
while (( SECONDS < deadline )); do
  if curl -fsS "$url/api/setup" -o "$body"; then
    break
  fi
  sleep 2
done
curl -fsS "$url/api/setup" -o "$body"

if [[ $(jq -r '.data.status // false' "$body") == true ]]; then
  echo 'NEWAPI_BOOTSTRAP_ALREADY_INITIALIZED'
  exit 0
fi

payload=$(jq -n --arg username "$username" --arg password "$password" '{username:$username,password:$password,confirmPassword:$password,SelfUseModeEnabled:false,DemoSiteEnabled:false}')
status=$(curl -sS -o "$body" -w '%{http_code}' -X POST -H 'Content-Type: application/json' --data "$payload" "$url/api/setup")
[[ "$status" == 200 ]] || { echo "NewAPI setup HTTP $status" >&2; exit 1; }
jq -e '.success == true' "$body" >/dev/null
curl -fsS "$url/api/setup" -o "$body"
[[ $(jq -r '.data.status // false' "$body") == true ]] || { echo 'NewAPI setup did not persist' >&2; exit 1; }
echo 'NEWAPI_BOOTSTRAP_PASS'
