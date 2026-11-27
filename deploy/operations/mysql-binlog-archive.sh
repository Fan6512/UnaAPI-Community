#!/usr/bin/env bash
set -Eeuo pipefail
umask 077

log() { printf '[UnaAPI binlog 归档] %s\n' "$*"; }
die() { log "失败：$*" >&2; exit 1; }
require_command() { command -v "$1" >/dev/null 2>&1 || die "缺少命令：$1"; }
require_value() { local name="$1"; [[ -n "${!name:-}" ]] || die "缺少配置：$name"; }

for name in MYSQL_CONTAINER MYSQL_BACKUP_USER MYSQL_SOCKET MYSQL_BACKUP_PASSWORD_FILE BACKUP_DIR AGE_RECIPIENT_FILE RCLONE_CONFIG BACKUP_REMOTE; do
  require_value "$name"
done
case "$BACKUP_DIR" in
  /var/backups/unaapi/*) ;;
  *) die "BACKUP_DIR 必须位于 /var/backups/unaapi/ 下" ;;
esac
[[ -r "$MYSQL_BACKUP_PASSWORD_FILE" ]] || die "无法读取备份密码文件"
[[ -r "$AGE_RECIPIENT_FILE" ]] || die "无法读取 age 公钥文件"
[[ -r "$RCLONE_CONFIG" ]] || die "无法读取 rclone 配置"
for command_name in docker age gzip sha256sum rclone flock mktemp find date awk; do
  require_command "$command_name"
done

docker inspect "$MYSQL_CONTAINER" >/dev/null 2>&1 || die "MySQL 容器不存在：$MYSQL_CONTAINER"
[[ "$(docker inspect -f '{{.State.Running}}' "$MYSQL_CONTAINER")" == "true" ]] || die "MySQL 容器未运行"

archive_dir="$BACKUP_DIR/binlog"
state_dir="$BACKUP_DIR/.binlog-state"
mkdir -p -- "$archive_dir" "$state_dir"
exec 9>/run/lock/unaapi-mysql-binlog-archive.lock
flock -n 9 || die "已有 binlog 归档任务正在运行"

password=$(tr -d '\r\n' < "$MYSQL_BACKUP_PASSWORD_FILE")
current_tmp_dir=""
cleanup() {
  if [[ -n "$current_tmp_dir" && "$current_tmp_dir" == "$BACKUP_DIR"/.binlog-tmp.* ]]; then
    rm -rf -- "$current_tmp_dir"
  fi
}
trap cleanup EXIT
[[ -n "$password" ]] || die "备份密码为空"

log "轮转当前 binlog 并读取日志清单"
mapfile -t binlogs < <(
  MYSQL_PWD="$password" docker exec -e MYSQL_PWD "$MYSQL_CONTAINER" \
    mysql --protocol=SOCKET --socket="$MYSQL_SOCKET" -u "$MYSQL_BACKUP_USER" -Nse 'FLUSH BINARY LOGS; SHOW BINARY LOGS' \
    | tr -d '\r' | awk 'NF {print $1}'
)
((${#binlogs[@]} >= 2)) || die "未获得可归档的已关闭 binlog"
active_index=$((${#binlogs[@]} - 1))
remote_base="${BACKUP_REMOTE%/}/binlog"

for ((index=0; index<active_index; index++)); do
  binlog_name=${binlogs[$index]}
  [[ "$binlog_name" =~ ^[A-Za-z0-9._-]+$ ]] || die "binlog 名称含非法字符：$binlog_name"
  marker="$state_dir/${binlog_name}.uploaded"
  [[ -e "$marker" ]] && continue

  tmp_dir=$(mktemp -d "$BACKUP_DIR/.binlog-tmp.XXXXXX")
  current_tmp_dir="$tmp_dir"
  plain="$tmp_dir/${binlog_name}.sql.gz"
  encrypted="$archive_dir/${binlog_name}.sql.gz.age"
  checksum="${encrypted}.sha256"

  log "归档 $binlog_name"
  if ! MYSQL_PWD="$password" docker exec -e MYSQL_PWD "$MYSQL_CONTAINER" \
      mysqlbinlog --read-from-remote-server --protocol=SOCKET --socket="$MYSQL_SOCKET" \
      --user="$MYSQL_BACKUP_USER" --verify-binlog-checksum "$binlog_name" \
      | gzip -9 > "$plain"; then
    rm -rf -- "$tmp_dir"
    die "读取 binlog 失败：$binlog_name"
  fi
  [[ -s "$plain" ]] || { rm -rf -- "$tmp_dir"; die "binlog 归档为空：$binlog_name"; }
  age -R "$AGE_RECIPIENT_FILE" -o "$tmp_dir/${binlog_name}.sql.gz.age" "$plain"
  mv -f -- "$tmp_dir/${binlog_name}.sql.gz.age" "$encrypted"
  rm -rf -- "$tmp_dir"
  current_tmp_dir=""
  (
    cd "$archive_dir"
    sha256sum "$(basename "$encrypted")" > "$(basename "$checksum")"
  )
  rclone --config "$RCLONE_CONFIG" copyto --checksum "$encrypted" "$remote_base/$(basename "$encrypted")"
  rclone --config "$RCLONE_CONFIG" copyto --checksum "$checksum" "$remote_base/$(basename "$checksum")"
  printf '%s|%s\n' "$(date -u +%Y%m%dT%H%M%SZ)" "$(basename "$encrypted")" > "$marker"
done

retention_days=${BINLOG_LOCAL_RETENTION_DAYS:-7}
[[ "$retention_days" =~ ^[0-9]+$ ]] || die "BINLOG_LOCAL_RETENTION_DAYS 必须是非负整数"
find "$archive_dir" -maxdepth 1 -type f \( -name '*.sql.gz.age' -o -name '*.sql.gz.age.sha256' \) -mtime "+$retention_days" -delete
log "归档完成；当前活动日志 ${binlogs[$active_index]} 未读取"
