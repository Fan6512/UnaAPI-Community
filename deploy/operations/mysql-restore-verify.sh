#!/usr/bin/env bash
set -Eeuo pipefail
umask 077

log() { printf '[UnaAPI 恢复校验] %s\n' "$*"; }
die() { log "失败：$*" >&2; exit 1; }
require_command() { command -v "$1" >/dev/null 2>&1 || die "缺少命令：$1"; }
require_value() { local name="$1"; [[ -n "${!name:-}" ]] || die "缺少配置：$name"; }

for name in MYSQL_DATABASE BACKUP_DIR AGE_IDENTITY_FILE RCLONE_CONFIG BACKUP_REMOTE RESTORE_MYSQL_IMAGE; do
  require_value "$name"
done
case "$BACKUP_DIR" in
  /var/backups/unaapi/*) ;;
  *) die "BACKUP_DIR 必须位于 /var/backups/unaapi/ 下" ;;
esac
[[ "$MYSQL_DATABASE" =~ ^[A-Za-z0-9_]+$ ]] || die "MYSQL_DATABASE 含非法字符"
[[ "$RESTORE_MYSQL_IMAGE" == *@sha256:* ]] || die "RESTORE_MYSQL_IMAGE 必须使用 digest 固定"
[[ -r "$AGE_IDENTITY_FILE" ]] || die "无法读取 age 私钥文件"
[[ -r "$RCLONE_CONFIG" ]] || die "无法读取 rclone 配置"
for command_name in docker age gzip sha256sum rclone flock mktemp openssl date stat sort tail; do
  require_command "$command_name"
done

restore_root="$BACKUP_DIR/restore-verify"
mkdir -p -- "$restore_root"
exec 9>/run/lock/unaapi-mysql-restore-verify.lock
flock -n 9 || die "已有恢复校验任务正在运行"

tmp_dir=$(mktemp -d "$restore_root/.tmp.XXXXXX")
container_name="unaapi-restore-verify-${BASHPID}-$(openssl rand -hex 4)"
container_created=false
cleanup() {
  if [[ "$container_created" == "true" ]]; then
    docker rm -f "$container_name" >/dev/null 2>&1 || true
  fi
  if [[ -n "${tmp_dir:-}" && "$tmp_dir" == "$restore_root"/.tmp.* ]]; then
    rm -rf -- "$tmp_dir"
  fi
}
trap cleanup EXIT

if [[ $# -gt 1 ]]; then
  die "仅允许传入一个本地加密备份路径"
fi
if [[ $# -eq 1 ]]; then
  source_backup="$1"
  [[ "$source_backup" == /* ]] || die "本地备份路径必须是绝对路径"
  [[ -r "$source_backup" ]] || die "无法读取本地备份"
  [[ -r "${source_backup}.sha256" ]] || die "缺少本地校验和文件"
  cp -- "$source_backup" "$tmp_dir/"
  cp -- "${source_backup}.sha256" "$tmp_dir/"
  encrypted="$tmp_dir/$(basename "$source_backup")"
else
  remote_base="${BACKUP_REMOTE%/}/full"
  latest=$(rclone --config "$RCLONE_CONFIG" lsf --files-only --include 'unaapi-full-*.sql.gz.age' "$remote_base" | tr -d '\r' | sort | tail -n 1)
  [[ -n "$latest" ]] || die "远端没有可恢复的全量备份"
  [[ "$latest" =~ ^unaapi-full-[0-9TZ]+\.sql\.gz\.age$ ]] || die "远端备份文件名不符合约定：$latest"
  log "下载远端备份 $latest"
  rclone --config "$RCLONE_CONFIG" copyto "$remote_base/$latest" "$tmp_dir/$latest"
  rclone --config "$RCLONE_CONFIG" copyto "$remote_base/${latest}.sha256" "$tmp_dir/${latest}.sha256"
  encrypted="$tmp_dir/$latest"
fi

(
  cd "$tmp_dir"
  sha256sum -c "$(basename "${encrypted}.sha256")"
) >/dev/null

root_password=$(openssl rand -hex 24)
log "启动无网络、无端口映射的临时 MySQL 容器"
MYSQL_ROOT_PASSWORD="$root_password" docker run -d --name "$container_name" --network none \
  -e MYSQL_ROOT_PASSWORD \
  -e MYSQL_DATABASE="$MYSQL_DATABASE" \
  "$RESTORE_MYSQL_IMAGE" >/dev/null
container_created=true

timeout_seconds=${RESTORE_STARTUP_TIMEOUT_SECONDS:-120}
[[ "$timeout_seconds" =~ ^[0-9]+$ ]] || die "RESTORE_STARTUP_TIMEOUT_SECONDS 必须是整数"
deadline=$((SECONDS + timeout_seconds))
until MYSQL_PWD="$root_password" docker exec -e MYSQL_PWD "$container_name" mysqladmin -uroot ping --silent >/dev/null 2>&1; do
  ((SECONDS < deadline)) || die "临时 MySQL 启动超时"
  sleep 2
done

log "导入加密备份"
age -d -i "$AGE_IDENTITY_FILE" "$encrypted" \
  | gzip -dc \
  | MYSQL_PWD="$root_password" docker exec -i -e MYSQL_PWD "$container_name" mysql -uroot "$MYSQL_DATABASE"

expected_min=${RESTORE_EXPECTED_MIN_TABLES:-10}
[[ "$expected_min" =~ ^[0-9]+$ ]] || die "RESTORE_EXPECTED_MIN_TABLES 必须是整数"
table_count=$(MYSQL_PWD="$root_password" docker exec -e MYSQL_PWD "$container_name" \
  mysql -uroot -Nse "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema='$MYSQL_DATABASE'")
[[ "$table_count" =~ ^[0-9]+$ ]] || die "无法读取恢复后的表数量"
((table_count >= expected_min)) || die "恢复后的表数量不足：$table_count < $expected_min"

migration_table=$(MYSQL_PWD="$root_password" docker exec -e MYSQL_PWD "$container_name" \
  mysql -uroot -Nse "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema='$MYSQL_DATABASE' AND table_name='schema_migrations'")
[[ "$migration_table" == "1" ]] || die "恢复结果缺少 schema_migrations"
migration_count=$(MYSQL_PWD="$root_password" docker exec -e MYSQL_PWD "$container_name" \
  mysql -uroot -Nse "SELECT COUNT(*) FROM ${MYSQL_DATABASE}.schema_migrations")

printf '%s|%s|tables=%s|migrations=%s\n' "$(date -u +%Y%m%dT%H%M%SZ)" "$(basename "$encrypted")" "$table_count" "$migration_count" \
  > "$restore_root/last-successful-restore-verify"
log "恢复校验成功：表 $table_count，迁移记录 $migration_count"
