#!/usr/bin/env bash
set -Eeuo pipefail

log() { printf '[UnaAPI 磁盘治理] %s\n' "$*"; }
die() { log "失败：$*" >&2; exit 1; }
require_command() { command -v "$1" >/dev/null 2>&1 || die "缺少命令：$1"; }

for command_name in docker df du date awk sort paste; do
  require_command "$command_name"
done

mode=${1:---report}
case "$mode" in
  --report|--prune-dangling-images) ;;
  *) die "仅支持 --report 或 --prune-dangling-images" ;;
esac

warning=${DISK_WARNING_PERCENT:-75}
critical=${DISK_CRITICAL_PERCENT:-85}
emergency=${DISK_EMERGENCY_PERCENT:-90}
for value in "$warning" "$critical" "$emergency"; do
  [[ "$value" =~ ^[0-9]+$ ]] || die "磁盘阈值必须是整数"
done
((warning < critical && critical < emergency && emergency <= 100)) || die "磁盘阈值顺序无效"

used=$(df -P / | awk 'NR==2 {gsub(/%/, "", $5); print $5}')
log "根盘使用率 ${used}%（告警 ${warning}% / 严重 ${critical}% / 紧急 ${emergency}%）"
docker system df

printf '\n[当前容器]\n'
docker ps -a --format '{{.Names}}|{{.Image}}|{{.Status}}'
printf '\n[悬空镜像]\n'
docker image ls --filter dangling=true --format '{{.ID}}|{{.CreatedSince}}|{{.Size}}'
printf '\n[卷清单：本脚本永不删除卷]\n'
while IFS= read -r volume; do
  [[ -n "$volume" ]] || continue
  mountpoint=$(docker volume inspect -f '{{.Mountpoint}}' "$volume")
  labels=$(docker volume inspect -f '{{json .Labels}}' "$volume")
  refs=$(docker ps -a --filter volume="$volume" --format '{{.Names}}' | paste -sd, -)
  size=$(du -sh "$mountpoint" 2>/dev/null | awk '{print $1}')
  printf '%s|size=%s|containers=%s|labels=%s\n' "$volume" "${size:-unknown}" "${refs:-unused}" "$labels"
done < <(docker volume ls -q)

printf '\n[容器日志文件]\n'
while IFS= read -r name; do
  [[ -n "$name" ]] || continue
  log_path=$(docker inspect -f '{{.LogPath}}' "$name")
  [[ -n "$log_path" && "$log_path" != '<no value>' ]] || continue
  size=$(du -h "$log_path" 2>/dev/null | awk '{print $1}')
  printf '%s|%s|%s\n' "$name" "${size:-unknown}" "$log_path"
done < <(docker ps -a --format '{{.Names}}')

if [[ "$mode" == "--report" ]]; then
  log "仅报告模式完成；没有删除任何内容"
  exit 0
fi

[[ "${UNAAPI_ALLOW_DANGLING_IMAGE_PRUNE:-NO}" == "YES" ]] || die "必须设置 UNAAPI_ALLOW_DANGLING_IMAGE_PRUNE=YES"
min_age_hours=${DANGLING_IMAGE_MIN_AGE_HOURS:-24}
[[ "$min_age_hours" =~ ^[0-9]+$ ]] || die "DANGLING_IMAGE_MIN_AGE_HOURS 必须是整数"
now_epoch=$(date +%s)
removed=0
while IFS= read -r image_id; do
  [[ -n "$image_id" ]] || continue
  created=$(docker image inspect -f '{{.Created}}' "$image_id")
  created_epoch=$(date -d "$created" +%s) || die "无法解析镜像创建时间：$image_id"
  age_hours=$(((now_epoch - created_epoch) / 3600))
  if ((age_hours < min_age_hours)); then
    log "跳过新镜像 $image_id（${age_hours} 小时）"
    continue
  fi
  log "删除无容器引用且超过 ${min_age_hours} 小时的悬空镜像：$image_id"
  docker image rm "$image_id"
  removed=$((removed + 1))
done < <(docker image ls --filter dangling=true -q | sort -u)

log "镜像清理完成：删除 $removed 个；卷删除始终禁用"
