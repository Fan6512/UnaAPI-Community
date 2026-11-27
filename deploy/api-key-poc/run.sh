#!/usr/bin/env bash
set -euo pipefail

if [[ $# -ne 3 ]]; then
  echo "usage: run.sh <unaapi-repo> <materialized-newapi> <release-dir>" >&2
  exit 2
fi

repo=$(realpath "$1")
newapi_source=$(realpath "$2")
release_dir=$(realpath -m "$3")
compose_file="$repo/deploy/api-key-poc/docker-compose.yml"
release_id=$(basename "$release_dir")
project="unaapi-api-key-${release_id//[^a-zA-Z0-9]/}"
runtime_dir="$release_dir/runtime"
secrets_dir="$release_dir/secrets"
evidence_dir="$release_dir/evidence"
distribution_dir="$release_dir/distribution"
env_file="$secrets_dir/compose.env"
go_proxy=${GOPROXY:-https://goproxy.cn,direct}
go_sumdb=${GOSUMDB:-sum.golang.google.cn}

require_digest_image() {
  local name=$1 value=${!1:-}
  [[ "$value" == *@sha256:* ]] || { echo "$name must be pinned by sha256 digest" >&2; exit 2; }
}

for image_var in GO_IMAGE RUNTIME_IMAGE MYSQL_IMAGE REDIS_IMAGE; do
  require_digest_image "$image_var"
done

# BuildKit 对本地 digest 引用仍会查询远端；可用本地别名必须指向相同 image ID。
runtime_build_image=${RUNTIME_BUILD_IMAGE:-$RUNTIME_IMAGE}
if [[ "$runtime_build_image" != "$RUNTIME_IMAGE" ]]; then
  [[ $(docker image inspect --format '{{.Id}}' "$runtime_build_image") == $(docker image inspect --format '{{.Id}}' "$RUNTIME_IMAGE") ]] \
    || { echo "RUNTIME_BUILD_IMAGE does not match RUNTIME_IMAGE digest" >&2; exit 2; }
fi

mkdir -p "$runtime_dir" "$secrets_dir" "$evidence_dir"
chmod 700 "$runtime_dir" "$secrets_dir" "$evidence_dir"

compose() {
  docker compose --env-file "$env_file" --project-name "$project" -f "$compose_file" "$@"
}

collect_logs() {
  if [[ -f "$env_file" ]]; then
    compose logs --no-color > "$evidence_dir/runtime.log" 2>&1 || true
  fi
}

cleanup() {
  local status=$?
  trap - EXIT
  collect_logs
  if [[ -f "$env_file" ]]; then
    compose down --volumes --remove-orphans >/dev/null 2>&1 || true
  fi
  rm -rf "$runtime_dir" "$secrets_dir"
  exit "$status"
}
trap cleanup EXIT

random_hex() { openssl rand -hex "$1"; }
random_b64() { openssl rand -base64 32 | tr -d '\r\n'; }

mysql_root_password=$(random_hex 24)
mysql_password=$(random_hex 24)
gateway_redis_password=$(random_hex 24)
delivery_redis_password=$(random_hex 24)
newapi_redis_password=$(random_hex 24)
jwt_secret=$(random_hex 32)
risk_secret=$(random_hex 32)
bff_secret=$(random_hex 32)
api_key_hmac_secret=$(random_hex 32)
machine_credential=$(random_hex 32)
newapi_session_secret=$(random_hex 32)
newapi_recovery_kek=$(random_b64)
delivery_kek=$(random_b64)
channel_kek=$(random_b64)
test_user_password="Poc$(random_hex 12)Aa1"

printf '{"current_version":"poc-v1","keys":{"poc-v1":"%s"}}\n' "$delivery_kek" > "$secrets_dir/delivery-keyring.json"
# Worker 也初始化渠道镜像处理器，PoC 必须提供独立 keyring 才能验证 API Key outbox。
printf '{"current_version":"poc-v1","keys":{"poc-v1":"%s"}}\n' "$channel_kek" > "$secrets_dir/admin-channel-keyring.json"
chmod 600 "$secrets_dir/delivery-keyring.json" "$secrets_dir/admin-channel-keyring.json"

newapi_tag="unaapi/new-api-batch-e:$release_id"
business_tag="unaapi/business-api-batch-e:$release_id"
runner_tag="unaapi/api-key-runner:$release_id"
# 从受控 manifest 读取 fork 版本，避免 PoC 脚本与发行物化树发生漂移。
manifest_path="$repo/integrations/new-api/manifest.json"
upstream_commit=$(python3 -c 'import json, sys; print(json.load(open(sys.argv[1], encoding="utf-8"))["upstream"]["commit"])' "$manifest_path")
result_tree=$(python3 -c 'import json, sys; print(json.load(open(sys.argv[1], encoding="utf-8"))["fork"]["tree"])' "$manifest_path")

for image in "$GO_IMAGE" "$RUNTIME_IMAGE" "$MYSQL_IMAGE" "$REDIS_IMAGE"; do
  # 已有同一 digest 的镜像可直接复用，离线 Preview 不依赖镜像仓库可用性。
  docker image inspect "$image" >/dev/null 2>&1 || docker pull "$image"
done

docker build --pull=false \
  --build-arg "GO_IMAGE=$GO_IMAGE" \
  --build-arg "GOPROXY=$go_proxy" \
  --build-arg "GOSUMDB=$go_sumdb" \
  --build-arg "UPSTREAM_COMMIT=$upstream_commit" \
  --build-arg "RESULT_TREE=$result_tree" \
  -f "$repo/integrations/new-api/release/Dockerfile.backend" -t "$newapi_tag" "$newapi_source"
docker build --pull=false \
  --build-arg "GO_IMAGE=$GO_IMAGE" --build-arg "RUNTIME_IMAGE=$runtime_build_image" \
  --build-arg "GOPROXY=$go_proxy" --build-arg "GOSUMDB=$go_sumdb" \
  -f "$repo/deploy/api-key-poc/Dockerfile.business-api" -t "$business_tag" "$repo"
# Runner 的镜像源默认值必须显式传入，防止空变量破坏 Debian sources 文件。
docker build --pull=false --build-arg "RUNTIME_IMAGE=$runtime_build_image" \
  --build-arg "DEBIAN_MIRROR=${DEBIAN_MIRROR:-http://deb.debian.org/debian}" \
  --build-arg "DEBIAN_SECURITY_MIRROR=${DEBIAN_SECURITY_MIRROR:-http://deb.debian.org/debian-security}" \
  -f "$repo/deploy/api-key-poc/Dockerfile.runner" -t "$runner_tag" "$repo"

newapi_image_id=$(docker image inspect --format '{{.Id}}' "$newapi_tag")
business_image_id=$(docker image inspect --format '{{.Id}}' "$business_tag")
runner_image_id=$(docker image inspect --format '{{.Id}}' "$runner_tag")

# CycloneDX 工具版本固定；只读取物化源码，不允许工具改写 go.mod/go.sum。
docker run --rm \
  -e "GOPROXY=$go_proxy" -e "GOSUMDB=$go_sumdb" \
  -v "$newapi_source:/src:ro" -v "$release_dir:/out" -w /src "$GO_IMAGE" \
  sh -ec 'go install github.com/CycloneDX/cyclonedx-gomod/cmd/cyclonedx-gomod@v1.9.0 && /go/bin/cyclonedx-gomod mod -json -output /out/new-api.cdx.json'

python3 "$repo/integrations/new-api/release/release.py" package \
  --repo "$repo" --source "$newapi_source" --sbom "$release_dir/new-api.cdx.json" \
  --output "$distribution_dir" --image-id "$newapi_image_id" --image-ref "$newapi_tag" \
  --base-image "go=$GO_IMAGE"

cat > "$env_file" <<EOF
MYSQL_IMAGE=$MYSQL_IMAGE
REDIS_IMAGE=$REDIS_IMAGE
NEWAPI_IMAGE=$newapi_tag
BUSINESS_IMAGE=$business_tag
RUNNER_IMAGE=$runner_tag
MYSQL_ROOT_PASSWORD=$mysql_root_password
MYSQL_PASSWORD=$mysql_password
GATEWAY_REDIS_PASSWORD=$gateway_redis_password
DELIVERY_REDIS_PASSWORD=$delivery_redis_password
NEWAPI_REDIS_PASSWORD=$newapi_redis_password
BUSINESS_MYSQL_DSN=una:$mysql_password@tcp(mysql:3306)/unaapi?parseTime=true&multiStatements=true&charset=utf8mb4
NEWAPI_MYSQL_DSN=una:$mysql_password@tcp(mysql:3306)/new_api?parseTime=true&charset=utf8mb4
GATEWAY_REDIS_URL=redis://default:$gateway_redis_password@redis-gateway:6379/0
DELIVERY_REDIS_URL=redis://default:$delivery_redis_password@redis-delivery:6379/0
NEWAPI_REDIS_URL=redis://default:$newapi_redis_password@redis-newapi:6379/0
NEWAPI_SESSION_SECRET=$newapi_session_secret
NEWAPI_MACHINE_CREDENTIAL=$machine_credential
NEWAPI_RECOVERY_KEK_B64=$newapi_recovery_kek
JWT_SECRET=$jwt_secret
RISK_HMAC_SECRET=$risk_secret
BFF_METADATA_SECRET=$bff_secret
API_KEY_HMAC_SECRET=$api_key_hmac_secret
NEWAPI_TOKEN_PROTECTIVE_QUOTA=1000000
TEST_USER_PASSWORD=$test_user_password
SECRETS_DIR=$secrets_dir
RUNTIME_DIR=$runtime_dir
EOF
chmod 600 "$env_file"

website_current_before=$(readlink -f /www/wwwroot/unaapi.com/current 2>/dev/null || true)
nginx_state_before=$(systemctl is-active nginx 2>/dev/null || true)

compose up -d mysql redis-gateway redis-delivery redis-newapi newapi migrate business-api worker runner
compose exec -T runner contract-test bootstrap
compose exec -T runner contract-test core

# Worker 停止期间提交创建与吊销，恢复后必须证明远端从未创建。
compose stop worker
compose exec -T runner contract-test create cancel-before-provision
compose exec -T runner contract-test revoke cancel-before-provision
compose start worker
compose exec -T runner contract-test assert-no-remote-provision cancel-before-provision

# NewAPI 中断时 outbox 必须重试；恢复后使用同一 operation 收敛为 active。
compose stop newapi
compose exec -T runner contract-test create newapi-outage
sleep 2
compose start newapi
compose exec -T runner contract-test assert-retry-active newapi-outage

collect_logs
while IFS= read -r raw; do
  [[ -n "$raw" ]] || continue
  if grep -Fq -- "$raw" "$evidence_dir/runtime.log" || grep -Fq -- "${raw#sk-}" "$evidence_dir/runtime.log"; then
    echo "raw key material found in runtime logs" >&2
    exit 1
  fi
done < "$runtime_dir/raw-canaries"

for container in $(compose ps -q); do
  bindings=$(docker inspect --format '{{json .HostConfig.PortBindings}}' "$container")
  [[ "$bindings" == null || "$bindings" == '{}' ]] || { echo "container published a host port: $container" >&2; exit 1; }
done

website_current_after=$(readlink -f /www/wwwroot/unaapi.com/current 2>/dev/null || true)
nginx_state_after=$(systemctl is-active nginx 2>/dev/null || true)
[[ "$website_current_before" == "$website_current_after" ]] || { echo "website current changed" >&2; exit 1; }
[[ "$nginx_state_before" == "$nginx_state_after" ]] || { echo "nginx state changed" >&2; exit 1; }

compose exec -T runner jq '. + {worker_restart:"pass",newapi_outage_retry:"pass",host_ports:"none"}' \
  /runtime/core-evidence.json > "$evidence_dir/runtime-evidence.json"
printf '{"newapi":"%s","business_api":"%s","runner":"%s"}\n' \
  "$newapi_image_id" "$business_image_id" "$runner_image_id" > "$evidence_dir/image-ids.json"
printf '{"before":"%s","after":"%s","nginx_before":"%s","nginx_after":"%s"}\n' \
  "$website_current_before" "$website_current_after" "$nginx_state_before" "$nginx_state_after" \
  > "$evidence_dir/host-safety.json"

python3 -m json.tool "$distribution_dir/release-record.json" >/dev/null
python3 -m json.tool "$evidence_dir/runtime-evidence.json" >/dev/null
python3 -m json.tool "$evidence_dir/image-ids.json" >/dev/null
python3 -m json.tool "$evidence_dir/host-safety.json" >/dev/null

# 仅在全部门禁通过后更新隔离 PoC 自己的 current，绝不触碰官网 current。
ln -sfn "$release_dir" "$(dirname "$(dirname "$release_dir")")/current"
sha256sum "$evidence_dir/runtime.log" "$evidence_dir/runtime-evidence.json" \
  "$distribution_dir/release-record.json" "$distribution_dir/new-api-corresponding-source.tar.gz" \
  > "$evidence_dir/checksums.sha256"

echo "BATCH_E_POC_PASS release=$release_dir image=$newapi_image_id"
