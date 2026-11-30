#!/usr/bin/env bash
set -Eeuo pipefail
umask 077

release_id=${1:?release id required}
archive=${2:?source archive required}
commit=${3:?commit required}
root=${UNAAPI_INSTALL_ROOT:-/opt/unaapi-business}
release_dir="$root/releases/$release_id"
shared="$root/shared"
secrets="$shared/secrets"
lock="$root/deploy.lock"
project=unaapi-business
vhost=${UNAAPI_NGINX_VHOST_PATH:-/etc/nginx/conf.d/unaapi.conf}
website_current=${UNAAPI_WEBSITE_CURRENT:-/var/www/unaapi/current}
public_origin=${UNAAPI_PUBLIC_ORIGIN:-http://127.0.0.1:8080}
public_origin=${public_origin%/}
public_host=${UNAAPI_PUBLIC_HOST:-127.0.0.1}
[[ "$vhost" == /* && "$vhost" != *".."* ]] || { echo 'UNAAPI_NGINX_VHOST_PATH 必须是安全的绝对路径' >&2; exit 1; }
[[ "$website_current" == /* && "$website_current" != *".."* ]] || { echo 'UNAAPI_WEBSITE_CURRENT 必须是安全的绝对路径' >&2; exit 1; }
[[ "$public_host" =~ ^[A-Za-z0-9.-]+$ ]] || { echo 'UNAAPI_PUBLIC_HOST 无效' >&2; exit 1; }
[[ "$public_origin" =~ ^https?://[A-Za-z0-9.-]+(:[0-9]{1,5})?$ ]] || { echo 'UNAAPI_PUBLIC_ORIGIN 无效' >&2; exit 1; }

offline_fail() {
  echo "OFFLINE_RELEASE_STOP: $*" >&2
  exit 1
}

if [[ ${4:-} == --images ]]; then
  # C0.6 receipt is the trust anchor for archive, image, platform and build identity.
  images_dir=${5:?C0.6 package directory required}
  source_sha=${6:?approved deployment source SHA256 required}
  runtime_env=${7:?approved runtime env file or --verify-inputs required}
  [[ "$release_id" =~ ^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$ &&
    "$commit" =~ ^[0-9a-f]{40}$ && "$source_sha" =~ ^[0-9a-f]{64}$ ]] ||
    offline_fail 'invalid release identity'
  if [[ "$runtime_env" == --verify-inputs ]]; then
    [[ $# == 7 ]] || offline_fail '--verify-inputs does not accept a route attestation'
  else
    [[ $# == 8 && ${8} == --callback-route-verified ]] ||
      offline_fail 'LIVE_ROUTE_NOT_VERIFIED: verify the configured callback proxy route before passing --callback-route-verified'
  fi
  [[ $(sha256sum < "$archive" | cut -d' ' -f1) == "$source_sha" ]] ||
    offline_fail 'deployment source SHA256 mismatch'
  receipt="$images_dir/offline-release-receipt.json"
  [[ $(sha256sum < "$receipt" | cut -d' ' -f1) == 1ed7dfa1b630011191e73d2f4cd886bfa2f5d3d3e1fdb071fd0349b14d4f0be9 ]] ||
    offline_fail 'C0.6 receipt SHA256 mismatch'
  image_rows=$(python3 - "$archive" "$commit" "${BASH_SOURCE[0]}" "$receipt" <<'PY'
import hashlib, json, pathlib, sys, tarfile

archive, commit, installer, receipt = sys.argv[1:]
with open(receipt, encoding="utf-8") as stream:
    release = json.load(stream)
with tarfile.open(archive, "r:gz") as source:
    if source.pax_headers.get("comment") != commit:
        raise SystemExit("deployment archive commit mismatch")
    required = ["deploy/business-initial/docker-compose.yml",
                "deploy/openresty/production/docker-compose.runtime.yml",
                "deploy/business-initial/bootstrap-newapi.sh", "deploy/business-initial/smoke.sh"]
    if any(not source.getmember(path).isfile() for path in required):
        raise SystemExit("deployment archive incomplete")
    script = source.extractfile("deploy/business-initial/install-release.sh").read()
    if script != pathlib.Path(installer).read_bytes():
        raise SystemExit("running installer differs from deployment archive")
    for name, digest in release["source"]["migration_git_blob_sha256"].items():
        sql = source.extractfile("services/business-api/migrations/" + name).read()
        if hashlib.sha256(sql).hexdigest() != digest:
            raise SystemExit(f"migration SQL differs from C0.6: {name}")
for role in ("business", "gateway", "fork"):
    image = release["images"][role]
    labels = image["binding_labels"]
    print(role, image["save_archive"]["path"], image["save_archive"]["sha256"], image["tag"],
          image["post_load_image_id"], image["post_load_linux_amd64_manifest_id"],
          image["platform"], labels["org.opencontainers.image.revision"],
          labels["com.unaapi.c05.receipt"], labels["com.unaapi.c05.context"])
PY
  )
  mapfile -t offline_images <<< "$image_rows"
  # Validate all archives before loading any of them.
  for row in "${offline_images[@]}"; do
    read -r role member digest _ <<< "$row"
    [[ -f "$images_dir/$member" ]] || offline_fail "missing archive: $member"
    [[ $(sha256sum < "$images_dir/$member" | cut -d' ' -f1) == "$digest" ]] ||
      offline_fail "archive SHA256 mismatch: $role"
  done
  if [[ "$runtime_env" != --verify-inputs ]]; then
    [[ -f "$runtime_env" ]] || offline_fail 'approved runtime env file missing'
    runtime_env=$(realpath "$runtime_env")
    exec 9>"$lock"
    flock -n 9 || offline_fail 'another release is running'
    [[ -L "$root/current" && ! -e "$release_dir" ]] || offline_fail 'existing current and unused release ID required'
  fi

  business_image="unaapi/business-api-initial:$release_id"
  gateway_image="unaapi/openresty-gateway:$release_id"
  newapi_image="unaapi/new-api-batch-e:$release_id"
  declare -A offline_tags=([business]="$business_image" [gateway]="$gateway_image" [fork]="$newapi_image")
  declare -A offline_image_ids offline_platform_ids
  id_format='{{.Id}}'
  binding_format='{{.Os}}/{{.Architecture}} {{index .Config.Labels "org.opencontainers.image.revision"}} {{index .Config.Labels "com.unaapi.c05.receipt"}} {{index .Config.Labels "com.unaapi.c05.context"}}'
  offline_check_tags() {
    local row role member digest from id platform_id platform revision inputs context tag
    for row in "${offline_images[@]}"; do
      read -r role member digest from id platform_id platform revision inputs context <<< "$row"
      tag=${offline_tags[$role]}
      [[ $(docker image inspect --format "$id_format" "$tag") == "$id" &&
        $(docker image inspect --platform linux/amd64 --format "$id_format $binding_format" "$tag") \
          == "$platform_id $platform $revision $inputs $context" ]] ||
        offline_fail "image ID, platform or label binding mismatch: $tag"
    done
  }
  docker info --format '{{.OSType}}/{{.Architecture}}' | grep -Eqx 'linux/(x86_64|amd64)' ||
    offline_fail 'Linux amd64 Docker daemon required'
  for row in "${offline_images[@]}"; do
    read -r role member digest from id platform_id _ <<< "$row"
    offline_image_ids[$role]=$id
    offline_platform_ids[$role]=$platform_id
    for tag in "$from" "${offline_tags[$role]}"; do
      existing=$(docker image inspect --format "$id_format" "$tag" 2>/dev/null) || continue
      [[ "$existing" == "$id" ]] || offline_fail "tag already bound to another image: $tag"
    done
  done
  for row in "${offline_images[@]}"; do
    read -r role member digest from id _ <<< "$row"
    docker image load --input "$images_dir/$member"
    [[ $(docker image inspect --format "$id_format" "$from") == "$id" ]] ||
      offline_fail "loaded image ID mismatch: $from"
    docker image tag "$from" "${offline_tags[$role]}"
  done
  offline_check_tags
  if [[ "$runtime_env" == --verify-inputs ]]; then
    echo "UNAAPI_OFFLINE_INPUTS_PASS release=$release_id installer=$commit"
    exit 0
  fi

  # Reuse only the checked C0.6 frontend/runner content. Runner has no long-running service.
  reused_rows=$(python3 - "$receipt" <<'PY'
import json, sys
with open(sys.argv[1], encoding="utf-8") as stream:
    reused = json.load(stream)["compose_sources_reused"]
for role in ("console", "admin", "runner"):
    print(reused[role]["compose_ref"], reused[role]["image_id"])
PY
  )
  mapfile -t reused_images <<< "$reused_rows"
  read -r console_image _ <<< "${reused_images[0]}"
  read -r admin_image _ <<< "${reused_images[1]}"
  read -r runner_image _ <<< "${reused_images[2]}"
  offline_check_reused() {
    local row tag id
    for row in "${reused_images[@]}"; do
      read -r tag id <<< "$row"
      [[ $(docker image inspect --format '{{.Id}} {{.Os}}/{{.Architecture}}' "$tag") == "$id linux/amd64" ]] ||
        offline_fail "required reused image unavailable or mismatched: $tag ($id)"
    done
  }
  offline_check_reused
  docker run --rm --network none --pull never --entrypoint /bin/bash "$runner_image" \
    -ec 'command -v curl >/dev/null && command -v jq >/dev/null'

  mkdir -p "$release_dir/repo" "$release_dir/evidence"
  tar -xzf "$archive" -C "$release_dir/repo"
  printf '%s\n' "$commit" > "$release_dir/COMMIT"
  printf '%s\n' "$source_sha" > "$release_dir/evidence/source-archive.sha256"
  printf '%s\n' "${offline_images[@]}" > "$release_dir/evidence/image-bindings.txt"
  # Keep the approved runtime secrets and configuration. Only override release-specific values.
  cp "$runtime_env" "$release_dir/compose.env"
  printf '\n%s\n' "BUSINESS_IMAGE=$business_image" "GATEWAY_IMAGE=$gateway_image" \
    "NEWAPI_IMAGE=$newapi_image" "CONSOLE_IMAGE=$console_image" "ADMIN_IMAGE=$admin_image" \
    "RUNNER_IMAGE=$runner_image" "UNA_IMAGE_API_ENABLED=false" "ADMIN_BOOTSTRAP_EXPECTED=false" \
    >> "$release_dir/compose.env"
  chmod 600 "$release_dir/compose.env"
  cat > "$release_dir/offline-business-ports.yml" <<'YAML'
services:
  business-api:
    ports:
      - "127.0.0.1:18082:8081"
YAML
  cd "$release_dir/repo"
  offline_compose() {
    local name=$1 file=$2
    shift 2
    # Shell variables must not override the approved env file or re-enable image serving.
    env -i PATH="$PATH" HOME="$HOME" DOCKER_HOST="${DOCKER_HOST:-}" \
      DOCKER_CONTEXT="${DOCKER_CONTEXT:-}" DOCKER_CONFIG="${DOCKER_CONFIG:-}" \
      docker compose -p "$name" --env-file "$release_dir/compose.env" -f "$file" "$@"
  }
  compose() {
    offline_compose "$project" deploy/business-initial/docker-compose.yml \
      -f "$release_dir/offline-business-ports.yml" "$@"
  }
  gateway_compose() { offline_compose unaapi-gateway deploy/openresty/production/docker-compose.runtime.yml "$@"; }
  compose --profile ops --profile smoke --profile billing-candidate config --quiet
  gateway_compose config --quiet
  offline_writers=(worker billing-ingest billing-settlement billing-reconcile)
  # Neither reconcile nor recreate infrastructure. Require the existing healthy DB and Redis.
  for svc in mysql redis-gateway redis-delivery redis-newapi; do
    container=$(compose ps -q "$svc")
    [[ -n "$container" && $(docker inspect --format '{{.State.Health.Status}}' "$container") == healthy ]] ||
      offline_fail "existing infrastructure not healthy: $svc"
  done
  for svc in newapi business-api "${offline_writers[@]}"; do
    [[ -n $(compose --profile billing-candidate ps --status running -q "$svc") ]] ||
      offline_fail "expected existing service is not running: $svc"
  done
  # Inspect in known service order. Credentials only travel through private pipes.
  declare -A current_containers
  runtime_services=(business-api worker billing-ingest billing-reconcile newapi gateway console admin)
  runtime_ids=()
  for svc in "${runtime_services[@]}"; do
    if [[ "$svc" == gateway ]]; then
      container=$(gateway_compose ps --status running -q "$svc")
    else
      container=$(compose --profile billing-candidate ps --status running -q "$svc")
    fi
    [[ "$container" =~ ^[0-9a-f]{64}$ ]] || offline_fail "expected one running container: $svc"
    current_containers[$svc]=$container
    runtime_ids+=("$container")
  done
  python3 - \
    <(compose --profile billing-candidate config --format json) \
    <(gateway_compose config --format json) \
    <(docker inspect --format '{{json .Config.Env}}' "${runtime_ids[@]}") \
    <(docker inspect --format '{{json .HostConfig.PortBindings}}' \
      "${current_containers[business-api]}" "${current_containers[newapi]}" "${current_containers[console]}" \
      "${current_containers[admin]}" "${current_containers[gateway]}") \
    "${runtime_ids[@]}" <<'PY'
import json, pathlib, subprocess, sys

config, gateway = (json.load(open(path)) for path in sys.argv[1:3])
services = {**config["services"], **gateway["services"]}
runtime_names = ("business-api", "worker", "billing-ingest", "billing-reconcile", "newapi", "gateway", "console", "admin")
containers = dict(zip(runtime_names, sys.argv[5:], strict=True))
with open(sys.argv[3]) as stream:
    live = {
        service: dict(entry.split("=", 1) for entry in json.loads(line))
        for service, line in zip(runtime_names, stream, strict=True)
    }
planned = {service: services[service].get("environment", {}) for service in runtime_names}
hmac_current = ("UNAAPI_KEY_HMAC_SECRET", "UNAAPI_KEY_HMAC_VERSION")
hmac_previous = ("UNAAPI_KEY_HMAC_PREVIOUS_SECRET", "UNAAPI_KEY_HMAC_PREVIOUS_VERSION")
required = {
    "business-api": (*hmac_current, "MYSQL_DSN", "REDIS_URL", "API_KEY_DELIVERY_REDIS_URL",
                     "JWT_SECRET", "AUTH_CODE_SECRET", "ADMIN_JWT_SECRET", "BFF_METADATA_SECRET", "ADMIN_BFF_METADATA_SECRET"),
    "worker": hmac_current,
    "gateway": hmac_current,
    "newapi": ("SQL_DSN", "REDIS_CONN_STRING", "SESSION_SECRET", "UNA_INTERNAL_PROVISION_TOKEN",
               "UNA_TOKEN_RECOVERY_KEK_B64", "UNA_TOKEN_RECOVERY_KEK_VERSION"),
    "console": ("BFF_METADATA_SECRET",),
    "admin": ("ADMIN_BFF_METADATA_SECRET",),
}
for service, keys in required.items():
    for key in keys:
        value = planned[service].get(key)
        if not value or value != live[service].get(key):
            raise SystemExit(f"{service} {key} missing or differs from running service")
for service in ("business-api", "worker", "gateway"):
    for key in hmac_previous:
        if (planned[service].get(key) or "") != (live[service].get(key) or ""):
            raise SystemExit(f"{service} {key} differs from running service")

# Worker/Billing prefer the file over the env value. Read only the active
# credential into memory and never relay command output or error text.
machine_key = "NEWAPI_INTERNAL_MACHINE_CREDENTIAL"
fork_token = planned["newapi"]["UNA_INTERNAL_PROVISION_TOKEN"]
try:
    billing_token = pathlib.Path(config["secrets"]["newapi-machine-credential"]["file"]).read_bytes().strip()
except (KeyError, OSError):
    raise SystemExit("planned newapi-machine-credential file unavailable") from None
if (planned["worker"].get(machine_key, "").strip().encode() != fork_token.encode()
        or billing_token != fork_token.encode()):
    raise SystemExit("planned NewAPI machine identity differs between Fork and writers")
for service in ("worker", "billing-ingest", "billing-reconcile"):
    secret_file = live[service].get(machine_key + "_FILE", "").strip()
    actual = live[service].get(machine_key, "").encode()
    if secret_file:
        try:
            actual = subprocess.check_output(
                ["docker", "exec", containers[service], "cat", "--", secret_file], stderr=subprocess.DEVNULL
            )
        except (OSError, subprocess.CalledProcessError):
            raise SystemExit(f"{service} {machine_key}_FILE unavailable") from None
    if actual.strip() != fork_token.encode():
        raise SystemExit(f"{service} {machine_key} differs from running service")
if services["migrate"]["environment"]["MYSQL_DSN"] != planned["business-api"]["MYSQL_DSN"]:
    raise SystemExit("migration DSN differs from Business API")
# Existing edge routes can depend on a host loopback binding absent from the stock Compose.
names = ("business-api", "newapi", "console", "admin", "gateway")
with open(sys.argv[4]) as stream:
    for name, line in zip(names, stream, strict=True):
        live = sorted((port, binding["HostIp"] or "0.0.0.0", binding["HostPort"])
                      for port, bindings in (json.loads(line) or {}).items() for binding in bindings or [])
        planned = sorted((f'{port["target"]}/{port.get("protocol", "tcp")}',
                          port.get("host_ip") or "0.0.0.0", str(port["published"]))
                         for port in services[name].get("ports", []))
        if live != planned:
            raise SystemExit(f"{name} published ports differ from the running service")
PY

  offline_sql() {
    compose exec -T mysql sh -ec 'MYSQL_PWD=$(cat /run/secrets/mysql-root-password) mysql -Nse "$1" -uroot' sh "$1"
  }
  serving_query="SELECT COUNT(*) FROM unaapi.model_pricing WHERE type='image' AND serving=1"
  expected_ledger=$(cd services/business-api/migrations && LC_ALL=C printf '%s\n' *.sql | LC_ALL=C sort)
  expected_ledger=$(printf '%s\n' "$expected_ledger" | grep -Ev '^004[01]_')
  existing_ledger=$(offline_sql 'SELECT version FROM unaapi.schema_migrations ORDER BY BINARY version')
  [[ "$existing_ledger" == "$expected_ledger" ]] ||
    offline_fail 'migration ledger differs from the pre-0040 release baseline; inspect before retry'
  offline_audit_ports() {
    local stack listings expected actual
    local format='{{.Label "com.docker.compose.service"}}|{{.Ports}}'
    for stack in "$project" unaapi-gateway; do
      listings=$(docker ps --filter "label=com.docker.compose.project=$stack" --format "$format")
      actual=$(awk -F'|' '{
          n = split($2, ports, ", ")
          for (i = 1; i <= n; i++) if (ports[i] ~ /->/) print $1 "|" ports[i]
        }' <<< "$listings" | LC_ALL=C sort)
      if [[ "$stack" == "$project" ]]; then
        expected=$(printf '%s\n' 'admin|127.0.0.1:14000->3000/tcp' \
          'business-api|127.0.0.1:18082->8081/tcp' 'console|127.0.0.1:13000->3000/tcp')
      else
        expected='gateway|127.0.0.1:18081->8080/tcp'
      fi
      [[ "$actual" == "$expected" ]] || offline_fail "unexpected published-port bindings: $stack"
    done
  }
  offline_check_running_images() {
    local svc role stack cid actual
    local format='{{.State.Status}}|{{index .Config.Labels "com.docker.compose.project"}}|{{index .Config.Labels "com.docker.compose.service"}}|{{.Image}}|{{with .ImageManifestDescriptor}}{{.Digest}}{{end}}'
    for svc in business-api "${offline_writers[@]}" newapi gateway; do
      stack=$project
      role=business
      if [[ "$svc" == gateway ]]; then
        stack=unaapi-gateway
        role=gateway
        cid=$(gateway_compose ps --status running -q "$svc")
      else
        if [[ "$svc" == newapi ]]; then role=fork; fi
        cid=$(compose --profile billing-candidate ps --status running -q "$svc")
      fi
      [[ "$cid" =~ ^[0-9a-f]{64}$ ]] ||
        offline_fail "expected one running candidate container: $svc; inspect before recovery"
      actual=$(docker container inspect --format "$format" "$cid")
      [[ "$actual" == "running|$stack|$svc|${offline_image_ids[$role]}|${offline_platform_ids[$role]}" ]] ||
        offline_fail "running candidate identity mismatch: $svc; inspect before recovery"
    done
  }
  offline_cutover() {
    offline_audit_ports
    [[ $(offline_sql "$serving_query") == 0 ]] || offline_fail 'image Serving must already be closed'
    [[ $(offline_sql "SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA='unaapi' AND TABLE_NAME IN ('image_api_reservations','image_api_key_owners')") == 0 ]] ||
      offline_fail 'IMG-002 tables exist without 0040/0041 ledger; inspect partial migration before retry'
    offline_check_tags
    offline_check_reused
    trap 'status=$?; echo "SCHEMA_STATE_UNKNOWN: migration attempted; no automatic service rollback" >&2; exit "$status"' ERR
    compose run --rm --no-deps --pull never migrate
    ledger=$(offline_sql "SELECT COUNT(*) FROM unaapi.schema_migrations WHERE version IN ('0040_image_api_reservations.sql','0041_image_api_commercial_contract.sql')")
    [[ "$ledger" == 2 ]] || offline_fail 'migration ledger incomplete; inspect schema before recovery'

    trap 'status=$?; echo "OFFLINE_CUTOVER_STOP: migrations recorded; inspect running services before recovery" >&2; exit "$status"' ERR
    offline_check_tags
    offline_check_reused
    # Stop old writers only after migration succeeds, before changing their Fork dependency.
    compose --profile billing-candidate stop -t 60 "${offline_writers[@]}"
    compose up -d --no-deps --no-build --pull never newapi
    # Upgrade bootstrap is a readiness check. Never initialize a fresh Fork database here.
    compose --profile ops run --rm --no-deps --pull never --entrypoint /bin/bash bootstrap-newapi -ec '
      deadline=$((SECONDS + 180))
      while (( SECONDS < deadline )); do
        if response=$(curl -q -fsS --request GET --noproxy "*" --max-time 5 "$NEWAPI_URL/api/setup"); then
          case $(jq -r "select(.success == true) | .data.status | select(type == \"boolean\")" <<< "$response") in
            true) exit 0 ;;
            false)
              echo "NewAPI setup incomplete; initialization requires separate approval" >&2
              exit 1 ;;
          esac
        fi
        sleep 2
      done
      echo "NewAPI GET /api/setup readiness timed out" >&2
      exit 1'
    offline_check_reused
    compose --profile billing-candidate up -d --no-deps --no-build --pull never \
      business-api "${offline_writers[@]}" console admin
    gateway_compose up -d --no-deps --no-build --pull never gateway
    offline_audit_ports
    compose --profile smoke run --rm --no-deps --pull never smoke > "$release_dir/evidence/smoke.log" 2>&1
    [[ $(offline_sql "$serving_query") == 0 ]] || offline_fail 'image Serving changed during release'
    offline_check_tags
    offline_check_reused
    offline_check_running_images
    compose --profile billing-candidate ps > "$release_dir/evidence/compose-ps.txt"
  }
  offline_cutover
  # S59/Nginx are edge-owned. Do not install a vhost, reload Nginx or change Serving.
  ln -s "$release_dir" "$release_dir/current.next"
  mv -Tf "$release_dir/current.next" "$root/current"
  trap - ERR
  echo "UNAAPI_OFFLINE_DEPLOY_PASS release=$release_id installer=$commit"
  exit 0
fi

newapi_bundle=${4:?NewAPI source bundle required}
verify_inputs_only=${5:-}
bootstrap_email_source=${ADMIN_BOOTSTRAP_EMAIL_FILE:-}
bootstrap_password_source=${ADMIN_BOOTSTRAP_PASSWORD_FILE:-}
bootstrap_dir="$release_dir/bootstrap"
bootstrap_email_file="$bootstrap_dir/admin-email"
bootstrap_password_file="$bootstrap_dir/admin-password"
bootstrap_requested=0
vhost_changed=0
migration_started=0
wechat_login_enabled=${WECHAT_LOGIN_ENABLED:-false}
next_public_wechat_login_enabled=${NEXT_PUBLIC_WECHAT_LOGIN_ENABLED:-false}

[[ "$wechat_login_enabled" == 'true' || "$wechat_login_enabled" == 'false' ]] || { echo 'WECHAT_LOGIN_ENABLED 只能是 true/false' >&2; exit 1; }
[[ "$next_public_wechat_login_enabled" == 'true' || "$next_public_wechat_login_enabled" == 'false' ]] || { echo 'NEXT_PUBLIC_WECHAT_LOGIN_ENABLED 只能是 true/false' >&2; exit 1; }
[[ "$wechat_login_enabled" == "$next_public_wechat_login_enabled" ]] || { echo '微信登录服务端与 Console 开关必须一致' >&2; exit 1; }

[[ -z "$verify_inputs_only" || "$verify_inputs_only" == '--verify-inputs' ]] || { echo '第五个参数只能是 --verify-inputs' >&2; exit 1; }
[[ "$release_id" =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ ]] || { echo '发布版本号无效' >&2; exit 1; }
[[ -f "$archive" ]] || { echo '发布归档不存在' >&2; exit 1; }
[[ -f "$newapi_bundle" ]] || { echo 'NewAPI 固定源码 bundle 不存在' >&2; exit 1; }
[[ "$commit" =~ ^[0-9a-f]{40}$ ]] || { echo '提交哈希无效' >&2; exit 1; }
newapi_bundle_sha256='8d36724f3a860c9c04a1e8976507b86c4b5ef9bc9eaeb60c8bde6d19e047a87e'
[[ "$(sha256sum "$newapi_bundle" | awk '{print $1}')" == "$newapi_bundle_sha256" ]] || { echo 'NewAPI 固定源码 bundle SHA-256 不匹配' >&2; exit 1; }
# 仅接受 Git 可克隆的固定源码 artifact；普通 tar.gz 即使同名也不得进入后续构建流程。
bundle_check_dir=$(mktemp -d "${TMPDIR:-/tmp}/unaapi-newapi-input.XXXXXX")
if ! git clone -q --no-checkout "$newapi_bundle" "$bundle_check_dir"; then
  rm -rf "$bundle_check_dir"
  echo 'NewAPI 固定源码 bundle 不是可克隆的 Git artifact' >&2
  exit 1
fi
rm -rf "$bundle_check_dir"
if [[ "$verify_inputs_only" == '--verify-inputs' ]]; then
  echo "UNAAPI_RELEASE_INPUTS_PASS release=$release_id commit=$commit"
  exit 0
fi

mkdir -p "$root/releases" "$shared" "$secrets"
chmod 700 "$root" "$root/releases" "$shared" "$secrets"
exec 9>"$lock"
flock -n 9 || { echo '另一个 UnaAPI 发布正在执行' >&2; exit 1; }

[[ ! -e "$release_dir" ]] || { echo '发布目录已存在' >&2; exit 1; }

site_before=$(readlink -f "$website_current" 2>/dev/null || true)
nginx_before=$(systemctl is-active nginx 2>/dev/null || true)
nginx -t >/dev/null
previous=$(readlink -f "$root/current" 2>/dev/null || true)

mkdir -p "$release_dir/repo" "$release_dir/evidence" "$bootstrap_dir"
tar -xzf "$archive" -C "$release_dir/repo"
printf '%s\n' "$commit" > "$release_dir/COMMIT"
sha256sum "$archive" > "$release_dir/evidence/source-archive.sha256"
chmod 755 "$release_dir" "$release_dir/repo" "$release_dir/evidence"
chmod 700 "$bootstrap_dir"
chmod 755 "$release_dir/repo/deploy/business-initial"/*.sh

secure_delete() {
  local file=$1
  [[ -e "$file" ]] || return 0
  if command -v shred >/dev/null 2>&1; then
    shred -u "$file"
  else
    rm -f "$file"
  fi
}

if [[ -n "$bootstrap_email_source" || -n "$bootstrap_password_source" ]]; then
  [[ -n "$bootstrap_email_source" && -n "$bootstrap_password_source" ]] || { echo '管理员 bootstrap 邮箱和密码文件必须同时提供' >&2; exit 1; }
  [[ -s "$bootstrap_email_source" && -s "$bootstrap_password_source" ]] || { echo '管理员 bootstrap 输入文件无效' >&2; exit 1; }
  install -m 0600 "$bootstrap_email_source" "$bootstrap_email_file"
  install -m 0600 "$bootstrap_password_source" "$bootstrap_password_file"
  secure_delete "$bootstrap_email_source"
  secure_delete "$bootstrap_password_source"
  [[ $(tr -d '\r\n' < "$bootstrap_email_file") == *@* ]] || { echo '管理员邮箱无效' >&2; exit 1; }
  [[ $(tr -d '\r\n' < "$bootstrap_password_file" | wc -c) -ge 16 ]] || { echo '管理员初始密码长度不足' >&2; exit 1; }
  bootstrap_requested=1
else
  : > "$bootstrap_email_file"
  : > "$bootstrap_password_file"
  chmod 600 "$bootstrap_email_file" "$bootstrap_password_file"
fi

# 调用方的一次性 /tmp 路径已销毁；清除同名环境变量，确保 Compose 使用 compose.env 中的版本私有路径。
unset ADMIN_BOOTSTRAP_EMAIL_FILE ADMIN_BOOTSTRAP_PASSWORD_FILE

random_hex_file() {
  local file=$1 bytes=$2
  if [[ ! -s "$file" ]]; then
    openssl rand -hex "$bytes" > "$file"
    chmod 600 "$file"
  fi
}

random_keyring_file() {
  local file=$1 key
  if [[ ! -s "$file" ]]; then
    key=$(openssl rand -base64 32 | tr -d '\r\n')
    printf '%s\n' "{\"current_version\":\"v1\",\"keys\":{\"v1\":\"$key\"}}" > "$file"
    unset key
    chmod 600 "$file"
  fi
}

random_hex_file "$secrets/mysql-root-password" 32
random_hex_file "$secrets/mysql-password" 32
random_hex_file "$secrets/gateway-redis-password" 32
random_hex_file "$secrets/delivery-redis-password" 32
random_hex_file "$secrets/newapi-redis-password" 32
random_hex_file "$secrets/newapi-root-password" 32
random_hex_file "$secrets/jwt-secret" 48
random_hex_file "$secrets/auth-code-secret" 48
random_hex_file "$secrets/risk-hmac-secret" 48
random_hex_file "$secrets/bff-metadata-secret" 48
random_hex_file "$secrets/api-key-hmac-secret" 48
random_hex_file "$secrets/newapi-machine-credential" 48
random_hex_file "$secrets/newapi-session-secret" 48
random_hex_file "$secrets/admin-jwt-secret" 48
random_hex_file "$secrets/admin-challenge-hmac-secret" 48
random_hex_file "$secrets/admin-recovery-hmac-secret" 48
random_hex_file "$secrets/admin-bff-metadata-secret" 48
random_keyring_file "$secrets/delivery-keyring.json"
random_keyring_file "$secrets/admin-mfa-keyring.json"
random_keyring_file "$secrets/admin-channel-keyring.json"

# 腾讯云 SES 凭据由专用 CAM 子用户提供，发布脚本只校验存在性与格式，不生成或输出明文。
for required in \
  tencent-ses-secret-id tencent-ses-secret-key tencent-ses-from-address \
  tencent-ses-verification-template-id tencent-ses-password-reset-template-id \
  smoke-user-email smoke-user-password; do
  [[ -s "$secrets/$required" ]] || { echo "缺少必需 SES Secret/配置文件：$required" >&2; exit 1; }
  chmod 600 "$secrets/$required"
done
[[ $(cat "$secrets/tencent-ses-verification-template-id") =~ ^[0-9]+$ ]] || { echo '邮件验证模板 ID 无效' >&2; exit 1; }
[[ $(cat "$secrets/tencent-ses-password-reset-template-id") =~ ^[0-9]+$ ]] || { echo '密码重置模板 ID 无效' >&2; exit 1; }
[[ $(cat "$secrets/tencent-ses-from-address") == *@* ]] || { echo '腾讯云 SES 发信地址无效' >&2; exit 1; }

# 留空即关闭渠道域名白名单；此时运行时仍拒绝非 HTTPS、非标准端口及私网/保留地址。
if [[ -f "$secrets/admin-channel-allowed-hosts" ]]; then
  admin_channel_allowed_hosts=$(tr -d '\r\n' < "$secrets/admin-channel-allowed-hosts")
else
  admin_channel_allowed_hosts=''
fi
if [[ -n "$admin_channel_allowed_hosts" ]]; then
  [[ "$admin_channel_allowed_hosts" =~ ^[A-Za-z0-9.-]+(,[A-Za-z0-9.-]+)*$ ]] || { echo '管理员渠道主机白名单无效' >&2; exit 1; }
fi

if [[ ! -s "$secrets/newapi-recovery-kek-b64" ]]; then
  openssl rand -base64 32 | tr -d '\r\n' > "$secrets/newapi-recovery-kek-b64"
  chmod 600 "$secrets/newapi-recovery-kek-b64"
fi

mysql_password=$(cat "$secrets/mysql-password")
gateway_password=$(cat "$secrets/gateway-redis-password")
delivery_password=$(cat "$secrets/delivery-redis-password")
newapi_redis_password=$(cat "$secrets/newapi-redis-password")

mysql_image='docker.m.daocloud.io/library/mysql@sha256:c831a0f11348d402b43d77453e17d770be2eef356615a2823fe0f5a0d6c8b9af'
redis_image='docker.m.daocloud.io/library/redis@sha256:6ab0b6e7381779332f97b8ca76193e45b0756f38d4c0dcda72dbb3c32061ab99'
go_image='docker.m.daocloud.io/library/golang@sha256:e38b9d87c900de416a12351135e18daa9e477a79faa60fcb108f9b8279b85f8c'
runtime_image='docker.m.daocloud.io/library/debian@sha256:7b140f374b289a7c2befc338f42ebe6441b7ea838a042bbd5acbfca6ec875818'
node_image='docker.m.daocloud.io/library/node@sha256:6c74791e557ce11fc957704f6d4fe134a7bc8d6f5ca4403205b2966bd488f6b3'
business_image="unaapi/business-api-initial:$release_id"
console_image="unaapi/console-initial:$release_id"
admin_image="unaapi/admin-initial:$release_id"
gateway_image="unaapi/openresty-gateway:$release_id"
runner_image="unaapi/api-key-runner:$release_id"

cd "$release_dir/repo"
newapi_source="$release_dir/new-api-source"
newapi_image="unaapi/new-api-batch-e:$release_id"
git clone -q "$newapi_bundle" "$newapi_source"
git -C "$newapi_source" checkout -q --detach 7c28993f6bd9e92616f3f578212577f8b7c40b45
[[ "$(git -C "$newapi_source" rev-parse HEAD)" == '7c28993f6bd9e92616f3f578212577f8b7c40b45' ]] || { echo 'NewAPI 固定源码提交不匹配' >&2; exit 1; }
[[ "$(git -C "$newapi_source" rev-parse HEAD^{tree})" == '93702ceeb4946a796743565267d3c269da3e38d1' ]] || { echo 'NewAPI 固定源码初始 tree 不匹配' >&2; exit 1; }
sha256sum "$newapi_bundle" > "$release_dir/evidence/newapi-source-bundle.sha256"
patch_dir="$release_dir/repo/integrations/new-api/patches"
manifest="$release_dir/repo/integrations/new-api/manifest.json"
expected_tree=$(python3 - "$manifest" <<'PY'
import json,sys
print(json.load(open(sys.argv[1],encoding='utf-8'))['fork']['tree'])
PY
)
patch_list=$(python3 - "$manifest" "$patch_dir" <<'PY'
import hashlib,json,pathlib,sys
manifest_path=pathlib.Path(sys.argv[1])
patch_dir=pathlib.Path(sys.argv[2])
items=json.loads(manifest_path.read_text(encoding='utf-8'))['patches']
expected=[item['file'] for item in items]
actual=sorted(path.name for path in patch_dir.glob('*.patch'))
if sorted(expected) != actual or len(expected) != len(set(expected)):
    raise SystemExit('patch set does not exactly match manifest')
for item in items:
    path=patch_dir/item['file']
    digest=hashlib.sha256(path.read_bytes()).hexdigest()
    if digest != item['sha256']:
        raise SystemExit(f"patch hash mismatch: {item['file']}")
    print(path)
PY
)
mapfile -t patch_files <<< "$patch_list"
unset patch_list
(( ${#patch_files[@]} > 0 )) || { echo 'manifest contains no patches' >&2; exit 1; }
for patch in "${patch_files[@]}"; do
  git -C "$newapi_source" -c user.name='UnaAPI Materializer' -c user.email='build@unaapi.invalid' am -- "$patch"
done
[[ "$(git -C "$newapi_source" rev-parse HEAD^{tree})" == "$expected_tree" ]] || { echo 'materialized NewAPI tree mismatch' >&2; exit 1; }
docker build --pull=false --build-arg GO_IMAGE="$go_image" \
  --build-arg RESULT_TREE="$expected_tree" --build-arg UPSTREAM_COMMIT=7c28993f6bd9e92616f3f578212577f8b7c40b45 \
  --build-arg GOPROXY='https://goproxy.cn,direct' --build-arg GOSUMDB='sum.golang.google.cn' \
  -f integrations/new-api/release/Dockerfile.backend -t "$newapi_image" "$newapi_source"
docker image inspect "$newapi_image" --format '{{.Id}}' > "$release_dir/evidence/newapi-image-id.txt"
printf '%s\n' "$expected_tree" > "$release_dir/evidence/newapi-result-tree.txt"
docker build --pull=false \
  --build-arg GO_IMAGE="$go_image" --build-arg RUNTIME_IMAGE="$runtime_image" \
  --build-arg GOPROXY='https://goproxy.cn,direct' --build-arg GOSUMDB='sum.golang.google.cn' \
  -f deploy/api-key-poc/Dockerfile.business-api -t "$business_image" .
docker build --pull=false --build-arg NODE_IMAGE="$node_image" \
  --build-arg NEXT_PUBLIC_WECHAT_LOGIN_ENABLED="$next_public_wechat_login_enabled" \
  -f deploy/business-initial/Dockerfile.console -t "$console_image" .
docker build --pull=false --build-arg NODE_IMAGE="$node_image" \
  -f deploy/business-initial/Dockerfile.admin -t "$admin_image" .
docker build --pull=false --build-arg RUNTIME_IMAGE="$runtime_image" \
  --build-arg DEBIAN_MIRROR='http://mirrors.aliyun.com/debian' \
  --build-arg DEBIAN_SECURITY_MIRROR='http://mirrors.aliyun.com/debian-security' \
  -f deploy/api-key-poc/Dockerfile.runner -t "$runner_image" .
docker build --pull=false \
  --build-arg OPENRESTY_IMAGE='docker.m.daocloud.io/openresty/openresty:1.27.1.2-0-alpine-fat' \
  -f deploy/openresty/Dockerfile.production -t "$gateway_image" deploy/openresty

compose_env="$release_dir/compose.env"
cat > "$compose_env" <<EOF
MYSQL_IMAGE=$mysql_image
REDIS_IMAGE=$redis_image
NEWAPI_IMAGE=$newapi_image
RUNNER_IMAGE=$runner_image
BUSINESS_IMAGE=$business_image
CONSOLE_IMAGE=$console_image
ADMIN_IMAGE=$admin_image
GATEWAY_IMAGE=$gateway_image
MYSQL_PASSWORD=$mysql_password
BUSINESS_MYSQL_DSN=una:$mysql_password@tcp(mysql:3306)/unaapi?parseTime=true&multiStatements=true&charset=utf8mb4
NEWAPI_MYSQL_DSN=una:$mysql_password@tcp(mysql:3306)/new_api?parseTime=true&charset=utf8mb4
GATEWAY_REDIS_URL=redis://default:$gateway_password@redis-gateway:6379/0
DELIVERY_REDIS_URL=redis://default:$delivery_password@redis-delivery:6379/0
NEWAPI_REDIS_URL=redis://default:$newapi_redis_password@redis-newapi:6379/0
NEWAPI_SESSION_SECRET=$(cat "$secrets/newapi-session-secret")
NEWAPI_MACHINE_CREDENTIAL=$(cat "$secrets/newapi-machine-credential")
NEWAPI_RECOVERY_KEK_B64=$(cat "$secrets/newapi-recovery-kek-b64")
JWT_SECRET=$(cat "$secrets/jwt-secret")
AUTH_CODE_SECRET=$(cat "$secrets/auth-code-secret")
RISK_HMAC_SECRET=$(cat "$secrets/risk-hmac-secret")
BFF_METADATA_SECRET=$(cat "$secrets/bff-metadata-secret")
API_KEY_HMAC_SECRET=$(cat "$secrets/api-key-hmac-secret")
ADMIN_JWT_SECRET=$(cat "$secrets/admin-jwt-secret")
ADMIN_CHALLENGE_HMAC_SECRET=$(cat "$secrets/admin-challenge-hmac-secret")
ADMIN_RECOVERY_HMAC_SECRET=$(cat "$secrets/admin-recovery-hmac-secret")
ADMIN_BFF_METADATA_SECRET=$(cat "$secrets/admin-bff-metadata-secret")
ADMIN_CHANNEL_ALLOWED_HOSTS=$admin_channel_allowed_hosts
NEWAPI_TOKEN_PROTECTIVE_QUOTA=1000000
TENCENT_SES_FROM_ADDRESS=$(cat "$secrets/tencent-ses-from-address")
TENCENT_SES_VERIFICATION_TEMPLATE_ID=$(cat "$secrets/tencent-ses-verification-template-id")
TENCENT_SES_PASSWORD_RESET_TEMPLATE_ID=$(cat "$secrets/tencent-ses-password-reset-template-id")
SECRETS_DIR=$secrets
GATEWAY_REDIS_PASSWORD_FILE=$secrets/gateway-redis-password
UNAAPI_BUSINESS_PRIVATE_NETWORK=unaapi-business_private
ADMIN_BOOTSTRAP_EMAIL_FILE=$bootstrap_email_file
ADMIN_BOOTSTRAP_PASSWORD_FILE=$bootstrap_password_file
ADMIN_BOOTSTRAP_ADOPT_EXISTING=true
SMOKE_USER_EMAIL_FILE=$secrets/smoke-user-email
SMOKE_USER_PASSWORD_FILE=$secrets/smoke-user-password
ADMIN_BOOTSTRAP_EXPECTED=$([[ $bootstrap_requested == 1 ]] && echo true || echo false)
CONSOLE_PORT=13000
ADMIN_PORT=14000
# 浏览器经 8080 同源访问，内部容器仍通过 Compose 网络通信。
CONSOLE_ORIGIN=$public_origin
ADMIN_ORIGIN=$public_origin
WECHAT_LOGIN_ENABLED=$wechat_login_enabled
NEXT_PUBLIC_WECHAT_LOGIN_ENABLED=$next_public_wechat_login_enabled
EOF
chmod 600 "$compose_env"
unset mysql_password gateway_password delivery_password newapi_redis_password

compose() {
  docker compose -p "$project" --env-file "$compose_env" -f deploy/business-initial/docker-compose.yml "$@"
}

gateway_compose() {
  docker compose -p unaapi-gateway --env-file "$compose_env" -f deploy/openresty/production/docker-compose.runtime.yml "$@"
}

restore_vhost() {
  (( vhost_changed == 1 )) || return 0
  if [[ -f "$release_dir/evidence/nginx-before.conf" ]]; then
    install -m 0644 "$release_dir/evidence/nginx-before.conf" "$vhost"
  else
    rm -f "$vhost"
  fi
  nginx -t >/dev/null 2>&1 && systemctl reload nginx >/dev/null 2>&1 || true
}

rollback() {
  status=$?
  if (( $# > 0 )); then status=$1; fi
  trap - ERR
  secure_delete "$bootstrap_password_file" || echo 'bootstrap password cleanup failed' >&2
  secure_delete "$bootstrap_email_file" || echo 'bootstrap email cleanup failed' >&2
  # A migration can leave committed DDL; restarting old writers is not a schema rollback.
  if (( migration_started )); then
    echo 'SCHEMA_STATE_UNKNOWN: migration started; automatic service rollback disabled; inspect database state before recovery' >&2
    exit "$status"
  fi
  echo '发布失败，开始回滚' >&2
  restore_vhost
  if [[ -n "$previous" && -f "$previous/compose.env" ]]; then
    previous_compose=(docker compose -p "$project" --env-file "$previous/compose.env" -f "$previous/repo/deploy/business-initial/docker-compose.yml")
    previous_gateway_compose=(docker compose -p unaapi-gateway --env-file "$previous/compose.env" -f "$previous/repo/deploy/openresty/production/docker-compose.runtime.yml")
    previous_services=(mysql redis-gateway redis-delivery redis-newapi newapi business-api worker console)
    if "${previous_compose[@]}" config --services | grep -qx admin; then
      previous_services+=(admin)
    fi
    "${previous_compose[@]}" up -d --remove-orphans "${previous_services[@]}" || true
    if [[ -f "$previous/repo/deploy/openresty/production/docker-compose.runtime.yml" ]]; then
      "${previous_gateway_compose[@]}" up -d --remove-orphans gateway || true
    else
      gateway_compose down --remove-orphans || true
    fi
  else
    compose down --remove-orphans || true
    gateway_compose down --remove-orphans || true
  fi
  exit "$status"
}
trap rollback ERR

compose up -d mysql redis-gateway redis-delivery redis-newapi newapi
compose --profile ops run --rm bootstrap-newapi
migration_started=1
compose run --rm migrate

admin_count=$(compose exec -T mysql sh -ec 'MYSQL_PWD=$(cat /run/secrets/mysql-root-password) mysql -Nse "SELECT COUNT(*) FROM unaapi.users WHERE role=\"admin\"" -uroot')
[[ "$admin_count" =~ ^[0-9]+$ ]] || { echo '无法确认管理员数量' >&2; rollback 1; }
if (( bootstrap_requested == 1 )); then
  # 显式输入既可创建首个管理员，也可按严格事务条件接管唯一遗留管理员。
  compose --profile ops run --rm bootstrap-admin
elif [[ "$admin_count" == 0 ]]; then
  echo '首次发布必须提供一次性管理员 bootstrap 输入' >&2
  rollback 1
fi

compose up -d business-api worker console admin
gateway_compose up -d gateway

compose ps > "$release_dir/evidence/compose-ps.txt"
docker image inspect "$business_image" "$console_image" "$admin_image" "$gateway_image" "$newapi_image" \
  --format '{{.RepoTags}}|{{.Id}}|{{json .RepoDigests}}' > "$release_dir/evidence/image-ids.txt"

published=$(docker ps --filter label=com.docker.compose.project="$project" --format '{{.Names}}|{{.Ports}}')
echo "$published" > "$release_dir/evidence/published-ports.txt"
unexpected=$(echo "$published" | grep -- '->' | grep -Ev '^unaapi-business-(console|admin)-1\|127\.0\.0\.1:(13000|14000)->3000/tcp$' || true)
[[ -z "$unexpected" ]] || { echo '检测到意外公开的容器端口' >&2; rollback 1; }
[[ $(echo "$published" | grep -c '^unaapi-business-console-1|127.0.0.1:13000->3000/tcp$') == 1 ]] || { echo 'Console 未仅绑定 127.0.0.1:13000' >&2; rollback 1; }
[[ $(echo "$published" | grep -c '^unaapi-business-admin-1|127.0.0.1:14000->3000/tcp$') == 1 ]] || { echo 'Admin 未仅绑定 127.0.0.1:14000' >&2; rollback 1; }
gateway_ports=$(docker ps --filter label=com.docker.compose.project=unaapi-gateway --format '{{.Names}}|{{.Ports}}')
[[ "$gateway_ports" == "unaapi-gateway-gateway-1|127.0.0.1:18081->8080/tcp" ]] || { echo 'Gateway 未仅绑定 127.0.0.1:18081' >&2; rollback 1; }
curl -fsS http://127.0.0.1:13000/login >/dev/null
curl -fsS http://127.0.0.1:14000/admin/login >/dev/null

if [[ -f "$vhost" ]]; then
  cp -a "$vhost" "$release_dir/evidence/nginx-before.conf"
fi
install -m 0644 deploy/nginx-example.conf "$vhost"
vhost_changed=1
nginx -t >/dev/null
systemctl reload nginx
[[ $(systemctl is-active nginx) == active ]] || { echo 'Nginx 未保持 active' >&2; rollback 1; }
[[ "$site_before" == $(readlink -f "$website_current" 2>/dev/null || true) ]] || { echo '官网 current 被意外修改' >&2; rollback 1; }
public_status=000
for _ in $(seq 1 30); do
  public_status=$(curl -sS -L -o /dev/null -w '%{http_code}' -H "Host: $public_host" "$public_origin/admin/" || true)
  [[ "$public_status" == 200 ]] && break
  sleep 1
done
[[ "$public_status" == 200 ]] || { echo "管理入口不可用：HTTP $public_status" >&2; rollback 1; }

# Smoke 结果必须在 current 切换前持久化；迁移后的失败禁止自动恢复旧 release/Nginx。
smoke_log="$release_dir/evidence/smoke.log"
# ERR is intentionally disabled here: a failed smoke must first persist its
# structured result, then take the explicit rollback path below.
trap - ERR
set +e
compose --profile smoke run --rm smoke >"$smoke_log" 2>&1
smoke_exit=$?
set -e
trap rollback ERR
printf '%s\n' "{\"exit_code\":$smoke_exit,\"bootstrap_expected\":$([[ $bootstrap_requested == 1 ]] && echo true || echo false)}" \
  > "$release_dir/evidence/smoke-result.json"
python3 -m json.tool "$release_dir/evidence/smoke-result.json" >/dev/null
[[ "$smoke_exit" == 0 ]] || { echo "发布 smoke 失败，详见 $smoke_log" >&2; rollback "$smoke_exit"; }

# bootstrap 明文只在 smoke 完成后销毁；首次管理员场景需要它验证强制改密阶段。
secure_delete "$bootstrap_password_file"
secure_delete "$bootstrap_email_file"
: > "$bootstrap_email_file"
: > "$bootstrap_password_file"
chmod 600 "$bootstrap_email_file" "$bootstrap_password_file"

printf '%s\n' "{\"release\":\"$release_id\",\"commit\":\"$commit\",\"website_current\":\"$site_before\",\"nginx_before\":\"$nginx_before\",\"console\":\"127.0.0.1:13000\",\"admin\":\"127.0.0.1:14000\",\"public_admin\":\"$public_origin/admin\"}" \
  > "$release_dir/evidence/deployment.json"
python3 -m json.tool "$release_dir/evidence/deployment.json" >/dev/null
sha256sum "$release_dir/COMMIT" "$release_dir/evidence/deployment.json" "$release_dir/evidence/image-ids.txt" "$release_dir/evidence/source-archive.sha256" "$release_dir/evidence/smoke.log" "$release_dir/evidence/smoke-result.json" > "$release_dir/evidence/checksums.sha256"
ln -sfn "$release_dir" "$root/current"
trap - ERR

echo "UNAAPI_ADMIN_DEPLOY_PASS release=$release_id commit=$commit console=127.0.0.1:13000 admin=127.0.0.1:14000"
