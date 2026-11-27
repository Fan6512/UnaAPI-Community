#!/usr/bin/env bash
set -Eeuo pipefail
umask 077

root=/opt/unaapi-business
release_arg=${1:?current release directory required}
email_file=${2:?email file required}
password_file=${3:?password file required}
confirmation_file=${4:?confirmation file required}
reason_file=${5:?reason file required}

secure_delete() {
  local file=$1
  [[ -e "$file" ]] || return 0
  if command -v shred >/dev/null 2>&1; then
    shred -u "$file"
  else
    rm -f "$file"
  fi
}

cleanup() {
  secure_delete "$email_file"
  secure_delete "$password_file"
  secure_delete "$confirmation_file"
  secure_delete "$reason_file"
}
trap cleanup EXIT

release_dir=$(readlink -f "$release_arg")
current_dir=$(readlink -f "$root/current")
[[ "$release_dir" == "$root"/releases/* && -d "$release_dir" ]] || { echo '恢复目录必须是 UnaAPI 版本目录' >&2; exit 1; }
[[ "$release_dir" == "$current_dir" ]] || { echo '仅允许在当前 UnaAPI 版本目录执行恢复' >&2; exit 1; }
[[ -f "$release_dir/compose.env" ]] || { echo '当前版本缺少 compose.env' >&2; exit 1; }

for file in "$email_file" "$password_file" "$confirmation_file" "$reason_file"; do
  resolved=$(readlink -f "$file")
  [[ "$resolved" == /tmp/* && -f "$resolved" && -s "$resolved" ]] || { echo '恢复输入必须是 /tmp 下的非空普通文件' >&2; exit 1; }
done

mapfile -t business_images < <(sed -n 's/^BUSINESS_IMAGE=//p' "$release_dir/compose.env")
mapfile -t mysql_dsns < <(sed -n 's/^BUSINESS_MYSQL_DSN=//p' "$release_dir/compose.env")
[[ ${#business_images[@]} -eq 1 && -n ${business_images[0]} ]] || { echo '当前版本 BUSINESS_IMAGE 无效' >&2; exit 1; }
[[ ${#mysql_dsns[@]} -eq 1 && -n ${mysql_dsns[0]} ]] || { echo '当前版本 BUSINESS_MYSQL_DSN 无效' >&2; exit 1; }

docker run --rm --network unaapi-business_private \
  --mount "type=bind,src=$(readlink -f "$email_file"),dst=/run/unaapi-recovery/email,readonly" \
  --mount "type=bind,src=$(readlink -f "$password_file"),dst=/run/unaapi-recovery/password,readonly" \
  --mount "type=bind,src=$(readlink -f "$confirmation_file"),dst=/run/unaapi-recovery/confirmation,readonly" \
  --mount "type=bind,src=$(readlink -f "$reason_file"),dst=/run/unaapi-recovery/reason,readonly" \
  -e "MYSQL_DSN=${mysql_dsns[0]}" \
  -e ADMIN_RECOVERY_EMAIL_FILE=/run/unaapi-recovery/email \
  -e ADMIN_RECOVERY_PASSWORD_FILE=/run/unaapi-recovery/password \
  -e ADMIN_RECOVERY_CONFIRMATION_FILE=/run/unaapi-recovery/confirmation \
  -e ADMIN_RECOVERY_REASON_FILE=/run/unaapi-recovery/reason \
  --entrypoint /usr/local/bin/una-admin-recovery \
  "${business_images[0]}"
