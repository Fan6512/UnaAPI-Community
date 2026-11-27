#!/usr/bin/env bash
set -Eeuo pipefail

log() { printf '[UnaAPI 运维检查] %s\n' "$*"; }
warning() { log "警告：$*" >&2; warnings=$((warnings + 1)); }
critical() { log "严重：$*" >&2; criticals=$((criticals + 1)); }

warnings=0
criticals=0
now_epoch=$(date +%s)
warning_disk=${DISK_WARNING_PERCENT:-75}
critical_disk=${DISK_CRITICAL_PERCENT:-85}
backup_max_age=${BACKUP_MAX_AGE_SECONDS:-93600}
connection_warning=${MYSQL_CONNECTION_WARNING_PERCENT:-70}
for value in "$warning_disk" "$critical_disk" "$backup_max_age" "$connection_warning"; do
  [[ "$value" =~ ^[0-9]+$ ]] || { log "严重：健康检查阈值必须是整数" >&2; exit 2; }
done
((warning_disk < critical_disk && critical_disk <= 100 && connection_warning <= 100)) || { log "严重：健康检查阈值范围无效" >&2; exit 2; }

used=$(df -P / | awk 'NR==2 {gsub(/%/, "", $5); print $5}')
backup_age=-1
backup_timestamp=0
restore_timestamp=0
mysql_connected=-1
mysql_max_connections=-1
if ((used >= critical_disk)); then
  critical "根盘使用率 ${used}%"
elif ((used >= warning_disk)); then
  warning "根盘使用率 ${used}%"
else
  log "根盘使用率正常：${used}%"
fi

marker="${BACKUP_DIR:-}/last-successful-full-backup"
if [[ -z "${BACKUP_DIR:-}" || ! -f "$marker" ]]; then
  critical "没有找到成功备份标记"
else
  marker_epoch=$(stat -c %Y "$marker")
  backup_timestamp="$marker_epoch"
  backup_age=$((now_epoch - marker_epoch))
  if ((backup_age > backup_max_age)); then
    critical "最近成功备份已超过 ${backup_max_age} 秒"
  else
    log "备份新鲜度正常：${backup_age} 秒"
  fi
fi

restore_marker="${BACKUP_DIR:-}/restore-verify/last-successful-restore-verify"
if [[ -n "${BACKUP_DIR:-}" && -f "$restore_marker" ]]; then
  restore_timestamp=$(stat -c %Y "$restore_marker")
  log "最近恢复校验标记：$restore_marker"
elif [[ "${RESTORE_VERIFY_REQUIRED:-false}" == "true" ]]; then
  warning "没有找到恢复校验成功标记"
else
  log "没有找到恢复校验成功标记；RESTORE_VERIFY_REQUIRED=false，仅输出指标"
fi

IFS=',' read -r -a containers <<< "${REQUIRED_CONTAINERS:-}"
for container in "${containers[@]}"; do
  container=${container//[[:space:]]/}
  [[ -n "$container" ]] || continue
  if ! docker inspect "$container" >/dev/null 2>&1; then
    critical "缺少容器：$container"
    continue
  fi
  state=$(docker inspect -f '{{.State.Status}}' "$container")
  health=$(docker inspect -f '{{if .State.Health}}{{.State.Health.Status}}{{else}}none{{end}}' "$container")
  if [[ "$state" != "running" ]]; then
    critical "容器未运行：$container ($state)"
  elif [[ "$health" == "unhealthy" ]]; then
    critical "容器健康检查失败：$container"
  else
    log "容器正常：$container ($health)"
  fi
done

if [[ -n "${MYSQL_CONTAINER:-}" && -n "${MYSQL_BACKUP_USER:-}" && -n "${MYSQL_SOCKET:-}" && -r "${MYSQL_BACKUP_PASSWORD_FILE:-}" ]]; then
  password=$(tr -d '\r\n' < "$MYSQL_BACKUP_PASSWORD_FILE")
  status=$(MYSQL_PWD="$password" docker exec -e MYSQL_PWD "$MYSQL_CONTAINER" \
    mysql --protocol=SOCKET --socket="$MYSQL_SOCKET" -u "$MYSQL_BACKUP_USER" -Nse 'SHOW GLOBAL STATUS' 2>/dev/null || true)
  variables=$(MYSQL_PWD="$password" docker exec -e MYSQL_PWD "$MYSQL_CONTAINER" \
    mysql --protocol=SOCKET --socket="$MYSQL_SOCKET" -u "$MYSQL_BACKUP_USER" -Nse 'SHOW GLOBAL VARIABLES' 2>/dev/null || true)
  connected=$(awk '$1=="Threads_connected" {print $2}' <<< "$status")
  running=$(awk '$1=="Threads_running" {print $2}' <<< "$status")
  slow=$(awk '$1=="Slow_queries" {print $2}' <<< "$status")
  max_connections=$(awk '$1=="max_connections" {print $2}' <<< "$variables")
  if [[ "$connected" =~ ^[0-9]+$ && "$max_connections" =~ ^[0-9]+$ && "$max_connections" -gt 0 ]]; then
    mysql_connected="$connected"
    mysql_max_connections="$max_connections"
    percent=$((connected * 100 / max_connections))
    if ((percent >= connection_warning)); then
      warning "MySQL 连接使用率 ${percent}%（${connected}/${max_connections}）"
    else
      log "MySQL 连接正常：${connected}/${max_connections}，运行线程 ${running:-unknown}，累计慢查询 ${slow:-unknown}"
    fi
  else
    critical "无法读取 MySQL 状态"
  fi
else
  critical "MySQL 健康检查配置不完整"
fi

if [[ -n "${OPS_TEXTFILE_DIR:-}" ]]; then
  mkdir -p -- "$OPS_TEXTFILE_DIR"
  tmp_metrics="$(mktemp "$OPS_TEXTFILE_DIR/.unaapi_ops.XXXXXX")"
  {
    printf '# HELP unaapi_ops_warnings UnaAPI 运维检查警告数量。\n'
    printf '# TYPE unaapi_ops_warnings gauge\n'
    printf 'unaapi_ops_warnings %s\n' "$warnings"
    printf '# HELP unaapi_ops_criticals UnaAPI 运维检查严重问题数量。\n'
    printf '# TYPE unaapi_ops_criticals gauge\n'
    printf 'unaapi_ops_criticals %s\n' "$criticals"
    printf '# HELP unaapi_root_disk_used_percent UnaAPI 根盘使用率百分比。\n'
    printf '# TYPE unaapi_root_disk_used_percent gauge\n'
    printf 'unaapi_root_disk_used_percent %s\n' "$used"
    printf '# HELP unaapi_backup_last_success_timestamp_seconds 最近成功全量备份的 Unix 时间。\n'
    printf '# TYPE unaapi_backup_last_success_timestamp_seconds gauge\n'
    printf 'unaapi_backup_last_success_timestamp_seconds %s\n' "$backup_timestamp"
    printf '# HELP unaapi_backup_age_seconds 最近成功全量备份距今秒数，-1 表示缺失。\n'
    printf '# TYPE unaapi_backup_age_seconds gauge\n'
    printf 'unaapi_backup_age_seconds %s\n' "$backup_age"
    printf '# HELP unaapi_restore_verify_last_success_timestamp_seconds 最近成功恢复校验的 Unix 时间。\n'
    printf '# TYPE unaapi_restore_verify_last_success_timestamp_seconds gauge\n'
    printf 'unaapi_restore_verify_last_success_timestamp_seconds %s\n' "$restore_timestamp"
    printf '# HELP unaapi_mysql_threads_connected MySQL 当前连接数，-1 表示未读取。\n'
    printf '# TYPE unaapi_mysql_threads_connected gauge\n'
    printf 'unaapi_mysql_threads_connected %s\n' "$mysql_connected"
    printf '# HELP unaapi_mysql_max_connections MySQL 最大连接数，-1 表示未读取。\n'
    printf '# TYPE unaapi_mysql_max_connections gauge\n'
    printf 'unaapi_mysql_max_connections %s\n' "$mysql_max_connections"
  } > "$tmp_metrics"
  mv -f -- "$tmp_metrics" "$OPS_TEXTFILE_DIR/unaapi_ops.prom"
  chmod 0644 "$OPS_TEXTFILE_DIR/unaapi_ops.prom"
fi

log "检查结束：警告 $warnings，严重 $criticals"
((criticals == 0)) || exit 2
((warnings == 0)) || exit 1
