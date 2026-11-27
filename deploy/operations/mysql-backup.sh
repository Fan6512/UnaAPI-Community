#!/usr/bin/env bash
set -Eeuo pipefail
umask 077

log() { printf '[UnaAPI 数据库备份] %s\n' "$*"; }
die() { log "失败：$*" >&2; exit 1; }
require_command() { command -v "$1" >/dev/null 2>&1 || die "缺少命令：$1"; }
require_value() { local name="$1"; [[ -n "${!name:-}" ]] || die "缺少配置：$name"; }

require_value MYSQL_CONTAINER
require_value MYSQL_DATABASE
require_value MYSQL_BACKUP_USER
require_value MYSQL_SOCKET
require_value MYSQL_BACKUP_PASSWORD_FILE
require_value BACKUP_DIR
require_value AGE_RECIPIENT_FILE
require_value RCLONE_CONFIG
require_value BACKUP_REMOTE

case "$BACKUP_DIR" in
  /var/backups/unaapi/*) ;;
  *) die "BACKUP_DIR 必须位于 /var/backups/unaapi/ 下" ;;
esac
[[ "$MYSQL_DATABASE" =~ ^[A-Za-z0-9_]+$ ]] || die "MYSQL_DATABASE 含非法字符"
[[ -r "$MYSQL_BACKUP_PASSWORD_FILE" ]] || die "无法读取备份密码文件"
[[ -r "$AGE_RECIPIENT_FILE" ]] || die "无法读取 age 公钥文件"
[[ -r "$RCLONE_CONFIG" ]] || die "无法读取 rclone 配置"

for command_name in docker age gzip sha256sum rclone flock mktemp find date; do
  require_command "$command_name"
done

docker inspect "$MYSQL_CONTAINER" >/dev/null 2>&1 || die "MySQL 容器不存在：$MYSQL_CONTAINER"
[[ "$(docker inspect -f '{{.State.Running}}' "$MYSQL_CONTAINER")" == "true" ]] || die "MySQL 容器未运行"

mkdir -p -- "$BACKUP_DIR"
lock_file=/run/lock/unaapi-mysql-backup.lock
exec 9>"$lock_file"
flock -n 9 || die "已有备份任务正在运行"

password=$(tr -d '\r\n' < "$MYSQL_BACKUP_PASSWORD_FILE")
[[ -n "$password" ]] || die "备份密码为空"
timestamp=$(date -u +%Y%m%dT%H%M%SZ)
base="unaapi-full-${timestamp}"
tmp_dir=$(mktemp -d "$BACKUP_DIR/.tmp.XXXXXX")
cleanup() {
  if [[ -n "${tmp_dir:-}" && "$tmp_dir" == "$BACKUP_DIR"/.tmp.* ]]; then
    rm -rf -- "$tmp_dir"
  fi
}
trap cleanup EXIT

plain="$tmp_dir/${base}.sql.gz"
encrypted="$BACKUP_DIR/${base}.sql.gz.age"
checksum="${encrypted}.sha256"

log "开始导出数据库 $MYSQL_DATABASE"
MYSQL_PWD="$password" docker exec -e MYSQL_PWD "$MYSQL_CONTAINER" \
  mysqldump --protocol=SOCKET --socket="$MYSQL_SOCKET" -u "$MYSQL_BACKUP_USER" \
  --single-transaction --quick --routines --triggers --events --hex-blob \
  --default-character-set=utf8mb4 \
  --set-gtid-purged=OFF --no-tablespaces "$MYSQL_DATABASE" \
  | gzip -9 > "$plain"
[[ -s "$plain" ]] || die "导出文件为空"

age -R "$AGE_RECIPIENT_FILE" -o "$tmp_dir/${base}.sql.gz.age" "$plain"
mv -f -- "$tmp_dir/${base}.sql.gz.age" "$encrypted"
(
  cd "$BACKUP_DIR"
  sha256sum "$(basename "$encrypted")" > "$(basename "$checksum")"
)

remote_base="${BACKUP_REMOTE%/}/full"
log "上传加密备份到异机存储"
rclone --config "$RCLONE_CONFIG" copyto --checksum "$encrypted" "$remote_base/$(basename "$encrypted")"
rclone --config "$RCLONE_CONFIG" copyto --checksum "$checksum" "$remote_base/$(basename "$checksum")"

printf '%s|%s\n' "$timestamp" "$(basename "$encrypted")" > "$BACKUP_DIR/last-successful-full-backup"
retention_days=${FULL_BACKUP_RETENTION_DAYS:-7}
[[ "$retention_days" =~ ^[0-9]+$ ]] || die "FULL_BACKUP_RETENTION_DAYS 必须是非负整数"
find "$BACKUP_DIR" -maxdepth 1 -type f \( -name 'unaapi-full-*.sql.gz.age' -o -name 'unaapi-full-*.sql.gz.age.sha256' \) -mtime "+$retention_days" -delete

log "完成：$(basename "$encrypted")"
