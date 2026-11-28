#!/usr/bin/env bash
set -Eeuo pipefail
umask 077

release_id=${1:?release id required}
archive=${2:?source archive required}
commit=${3:?commit required}
root=${UNAAPI_INSTALL_ROOT:-/opt/unaapi-business}
release_dir="$root/releases/$release_id"
previous=$(readlink -f "$root/current")
vhost=${UNAAPI_NGINX_VHOST_PATH:-/etc/nginx/conf.d/unaapi.conf}
public_origin=${UNAAPI_PUBLIC_ORIGIN:-http://127.0.0.1:8080}
public_origin=${public_origin%/}
public_host=${UNAAPI_PUBLIC_HOST:-127.0.0.1}
[[ "$vhost" == /* && "$vhost" != *".."* ]] || { echo 'UNAAPI_NGINX_VHOST_PATH 必须是安全的绝对路径' >&2; exit 1; }
[[ "$public_host" =~ ^[A-Za-z0-9.-]+$ ]] || { echo 'UNAAPI_PUBLIC_HOST 无效' >&2; exit 1; }
[[ "$public_origin" =~ ^https?://[A-Za-z0-9.-]+(:[0-9]{1,5})?$ ]] || { echo 'UNAAPI_PUBLIC_ORIGIN 无效' >&2; exit 1; }
project=unaapi-business
gateway_project=unaapi-gateway
vhost_changed=0
upgrade_complete=0

[[ -n "$previous" && -f "$previous/compose.env" ]] || { echo '仅支持从既有版本升级' >&2; exit 1; }
[[ -f "$archive" && "$commit" =~ ^[0-9a-f]{40}$ && ! -e "$release_dir" ]] || { echo '升级输入无效' >&2; exit 1; }
mkdir -p "$release_dir/repo" "$release_dir/evidence"
tar -xzf "$archive" -C "$release_dir/repo"
printf '%s\n' "$commit" > "$release_dir/COMMIT"
install -m 0600 "$previous/compose.env" "$release_dir/compose.env"
chmod 755 "$release_dir/repo/deploy/business-initial"/*.sh

business_image="unaapi/business-api-initial:$release_id"
gateway_image="unaapi/openresty-gateway:$release_id"
cat >> "$release_dir/compose.env" <<EOF
BUSINESS_IMAGE=$business_image
GATEWAY_IMAGE=$gateway_image
GATEWAY_REDIS_PASSWORD_FILE=$root/shared/secrets/gateway-redis-password
UNAAPI_BUSINESS_PRIVATE_NETWORK=unaapi-business_private
UNAAPI_BUSINESS_FRONTEND_NETWORK=unaapi-business_frontend
EOF

cd "$release_dir/repo"
docker build --pull=false \
  --build-arg GO_IMAGE='docker.m.daocloud.io/library/golang@sha256:ec3aee34931da53a73bcbfcd7a60a510a65efb101821b1a589ccc489d0b3dbe8' \
  --build-arg RUNTIME_IMAGE='docker.m.daocloud.io/library/debian@sha256:7b140f374b289a7c2befc338f42ebe6441b7ea838a042bbd5acbfca6ec875818' \
  --build-arg GOPROXY='https://goproxy.cn,direct' --build-arg GOSUMDB='sum.golang.google.cn' \
  -f deploy/api-key-poc/Dockerfile.business-api -t "$business_image" .
docker build --pull=false \
  --build-arg OPENRESTY_IMAGE='docker.m.daocloud.io/openresty/openresty:1.27.1.2-0-alpine-fat' \
  -f deploy/openresty/Dockerfile.production -t "$gateway_image" deploy/openresty

compose() { docker compose -p "$project" --env-file "$release_dir/compose.env" -f deploy/business-initial/docker-compose.yml "$@"; }
gateway() { docker compose -p "$gateway_project" --env-file "$release_dir/compose.env" -f deploy/openresty/production/docker-compose.runtime.yml "$@"; }
old_compose() { docker compose -p "$project" --env-file "$previous/compose.env" -f "$previous/repo/deploy/business-initial/docker-compose.yml" "$@"; }
old_worker() { old_compose up -d --no-deps worker; }
old_gateway() { docker compose -p "$gateway_project" --env-file "$previous/compose.env" -f "$previous/repo/deploy/openresty/production/docker-compose.runtime.yml" "$@"; }

# 在停止旧实例前，确认回滚所需发行文件及环境仍可解析。
old_gateway config --quiet

stop_gateway() {
  gateway down --remove-orphans >/dev/null 2>&1 || return 1
  [[ -z "$(docker ps -aq --filter label=com.docker.compose.project="$gateway_project")" ]]
}

rollback() {
  status=${1:-1}
  trap - EXIT ERR
  set +e
  (( status != 0 )) || status=1
  rollback_failed=0
  rollback_log="$release_dir/evidence/rollback.log"
  printf 'original_exit=%s\n' "$status" > "$rollback_log"
  rollback_epoch=$(old_compose exec -T redis-gateway sh -ec 'REDISCLI_AUTH=$(cat /run/secrets/redis-password) redis-cli --raw GET una:gateway_cache:epoch' || true)
  if [[ ! "$rollback_epoch" =~ ^[1-9][0-9]*$ ]]; then
    rollback_failed=1
    rollback_epoch=0
  fi
  stop_gateway >>"$rollback_log" 2>&1 || rollback_failed=1
  old_worker >>"$rollback_log" 2>&1 || rollback_failed=1
  # down 会删除网关容器，恢复 worker/current 不会重新创建旧网关。
  old_gateway up -d --force-recreate gateway >>"$rollback_log" 2>&1 || rollback_failed=1
  if (( vhost_changed )); then
    install -m 0644 "$release_dir/evidence/nginx-before.conf" "$vhost" >>"$rollback_log" 2>&1 || rollback_failed=1
    if nginx -t >>"$rollback_log" 2>&1; then
      systemctl reload nginx >>"$rollback_log" 2>&1 || rollback_failed=1
    else
      rollback_failed=1
    fi
  fi
  ln -sfn "$previous" "$root/current" >>"$rollback_log" 2>&1 || rollback_failed=1
  restored_status=000
  for _ in $(seq 1 30); do
    restored_status=$(curl -sS -o /dev/null -w '%{http_code}' --max-time 2 http://127.0.0.1:18081/v1/models || true)
    [[ "$restored_status" == 401 ]] && break
    sleep 1
  done
  [[ "$restored_status" == 401 ]] || rollback_failed=1
  restored_ready=''
  restored_epoch=''
  for _ in $(seq 1 30); do
    restored_ready=$(old_compose exec -T redis-gateway sh -ec 'REDISCLI_AUTH=$(cat /run/secrets/redis-password) redis-cli --raw GET una:gateway_cache:ready' || true)
    restored_epoch=$(old_compose exec -T redis-gateway sh -ec 'REDISCLI_AUTH=$(cat /run/secrets/redis-password) redis-cli --raw GET una:gateway_cache:epoch' || true)
    [[ "$restored_ready" == ready && "$restored_epoch" =~ ^[1-9][0-9]*$ ]] && (( restored_epoch > rollback_epoch )) && break
    sleep 1
  done
  # 新 epoch 才证明旧 worker 已完成重建，不能误用候选遗留的 ready。
  if [[ "$restored_ready" != ready || ! "$restored_epoch" =~ ^[1-9][0-9]*$ ]] || ! (( restored_epoch > rollback_epoch )); then
    rollback_failed=1
  fi
  printf 'rollback_failed=%s gateway_http=%s ready=%s epoch=%s\n' "$rollback_failed" "$restored_status" "$restored_ready" "$restored_epoch" >> "$rollback_log"
  if (( rollback_failed )); then
    echo 'UNAAPI_GATEWAY_ROLLBACK_FAILED：保留失败发行与 rollback.log，需人工恢复' >&2
  else
    echo 'UNAAPI_GATEWAY_ROLLBACK_RESTORED' >&2
  fi
  exit "$status"
}
trap 'status=$?; if (( upgrade_complete == 0 )); then rollback "$status"; fi' EXIT

# 候选网关属于可重建派生状态；先停止其重启循环，再从本版本镜像创建唯一实例。
stop_gateway || { echo '无法确认旧 gateway 已停止' >&2; exit 1; }
gateway up -d --force-recreate gateway
gateway_ports=$(docker ps --filter name='^/unaapi-gateway-gateway-1$' --format '{{.Names}}|{{.Ports}}')
[[ "$gateway_ports" == 'unaapi-gateway-gateway-1|127.0.0.1:18081->8080/tcp' ]] || { echo "gateway 端口发布无效：$gateway_ports" >&2; exit 1; }

for _ in $(seq 1 30); do
  status=$(curl -sS -o /dev/null -w '%{http_code}' --max-time 2 http://127.0.0.1:18081/v1/models || true)
  [[ "$status" == 401 ]] && break
  sleep 1
done
[[ "$status" == 401 ]] || { echo "gateway preflight failed: HTTP $status" >&2; exit 1; }

# 仅 worker 持有缓存发布职责；其他业务容器不因本次网关升级而重启。
previous_epoch=$(compose exec -T redis-gateway sh -ec 'REDISCLI_AUTH=$(cat /run/secrets/redis-password) redis-cli --raw GET una:gateway_cache:epoch' || true)
[[ "$previous_epoch" =~ ^[1-9][0-9]*$ ]] || { echo '无法确认升级前缓存 epoch' >&2; exit 1; }
compose up -d --no-deps worker
for _ in $(seq 1 30); do
  ready=$(compose exec -T redis-gateway sh -ec 'REDISCLI_AUTH=$(cat /run/secrets/redis-password) redis-cli --raw GET una:gateway_cache:ready' || true)
  epoch=$(compose exec -T redis-gateway sh -ec 'REDISCLI_AUTH=$(cat /run/secrets/redis-password) redis-cli --raw GET una:gateway_cache:epoch' || true)
  [[ "$ready" == ready && "$epoch" =~ ^[1-9][0-9]*$ ]] && (( epoch > previous_epoch )) && break
  sleep 1
done
[[ "$ready" == ready && "$epoch" =~ ^[1-9][0-9]*$ ]] && (( epoch > previous_epoch )) || { echo 'gateway cache did not rebuild into a new epoch' >&2; exit 1; }

cp -a "$vhost" "$release_dir/evidence/nginx-before.conf"
vhost_changed=1
install -m 0644 deploy/nginx-example.conf "$vhost"
nginx -t
systemctl reload nginx
[[ $(systemctl is-active nginx) == active ]] || { echo 'nginx inactive after reload' >&2; exit 1; }
# 优雅重载期间旧 worker 可能短暂继续接受请求；等待新 vhost 接管而非误回滚。
status=000
for _ in $(seq 1 30); do
  # 回环探测必须携带备案前公网入口的 Host，避免命中其他默认 vhost。
  status=$(curl -sS -H "Host: $public_host" -o /dev/null -w '%{http_code}' --max-time 3 "$public_origin/v1/models" || true)
  [[ "$status" == 401 ]] && break
  sleep 1
done
[[ "$status" == 401 ]] || { echo "public gateway check failed: HTTP $status" >&2; exit 1; }
docker image inspect "$business_image" "$gateway_image" --format '{{.RepoTags}}|{{.Id}}' > "$release_dir/evidence/image-ids.txt"
ln -sfn "$release_dir" "$root/current"
upgrade_complete=1
trap - EXIT
printf 'UNAAPI_GATEWAY_UPGRADE_PASS release=%s commit=%s\n' "$release_id" "$commit"
