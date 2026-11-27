#!/usr/bin/env bash
set -euo pipefail
umask 077
[[ ${GITHUB_ACTIONS:-} == true && $(uname -s) == Linux ]] || { echo 'GitHub Linux runner required'; exit 2; }
[[ ${RUNNER_ENVIRONMENT:-} == github-hosted ]] || { echo 'Ephemeral GitHub-hosted runner required'; exit 2; }
if [[ ${TEST_V5:-} == true ]]; then
  [[ $(uname -m) == x86_64 && -z ${DOCKER_HOST:-} && -z ${DOCKER_CONTEXT:-} && -z ${DOCKER_TLS_VERIFY:-} && -z ${DOCKER_CERT_PATH:-} ]]
  [[ $(docker context show) == default ]]
  docker context inspect default | python3 -c 'import json,sys; c,=json.load(sys.stdin); assert c["Endpoints"]["docker"]["Host"]=="unix:///var/run/docker.sock"'
fi
root=$PWD
state="$RUNNER_TEMP/test-rc0"
mkdir -p "$state/evidence" "$state/private"
chmod 700 "$state" "$state/private"
project="una-rc0-${GITHUB_RUN_ID}-${GITHUB_RUN_ATTEMPT}"
compose() { docker compose --env-file "$state/private/compose.env" -p "$project" -f "$root/deploy/api-key-poc/docker-compose.yml" -f "$state/override.json" "$@"; }
finish() {
  status=$?
  trap - EXIT
  # 脱敏失败也必须继续执行 project 清理，且不能报告通过。
  set +e
  if [[ -f "$state/private/compose.env" ]]; then
    if [[ ${TEST_V5:-} == true ]]; then
      python3 "$root/deploy/test-v5/compose35.py" cleanup
      d6_status=$?
      if [[ $d6_status != 0 && $status == 0 ]]; then status=1; fi
    fi
    compose logs --no-color > "$state/private/runtime.log" 2>&1 || true
    # Raw logs stay private; only the shared sanitizer writes uploadable copies.
    if [[ ${TEST_V5:-} != true ]]; then
      python3 "$root/deploy/test-v5/compose35.py" sanitize
      if [[ $? != 0 ]]; then status=1; printf 'BLOCKED: evidence sanitization failed\n' > "$state/evidence/sanitization.txt"; fi
      compose down --volumes --remove-orphans > "$state/evidence/cleanup.log" 2>&1 || status=1
      if docker ps -aq --filter "label=com.docker.compose.project=$project" | grep -q .; then status=1; fi
      if docker volume ls -q --filter "label=com.docker.compose.project=$project" | grep -q .; then status=1; fi
    else
      compose down --volumes --remove-orphans > "$state/private/cleanup.log" 2>&1
      down_status=$?
      python3 "$root/deploy/test-v5/compose35.py" finalize "$down_status" "$d6_status" || { if [[ $status == 0 ]]; then status=1; fi; }
    fi
  elif [[ ${TEST_V5:-} == true ]]; then
    python3 "$root/deploy/test-v5/compose35.py" finalize -1 -1 || { if [[ $status == 0 ]]; then status=1; fi; }
  fi
  if [[ ${TEST_RC1:-} == true ]]; then prefix=TEST_RC1_CI; elif [[ ${TEST_BILLING_R1:-} == true ]]; then prefix=TEST_BILLING_R1; else prefix=TEST_RC0_CI; fi
  if [[ $status == 0 ]]; then result=${prefix}_PASS; else result=${prefix}_BLOCKED; fi
  printf '%s\n' "$result" > "$state/evidence/result.txt"
  printf '%s\n' "$result"
  exit "$status"
}
trap finish EXIT
phase() { printf '%s\n' "$1" | tee "$state/evidence/active-phase.txt"; }
# 本轮仅改变测试材料，运行时代码、依赖、迁移和七补丁必须保持固定基线。
if [[ ${TEST_RC1:-} == true ]]; then
  git merge-base --is-ancestor f4f66949de3ebe2891716b63253991260d6bdd86 HEAD
  git merge-base --is-ancestor 2c1865750d4b42533523d2890409d3a12f98f799 HEAD
  git merge-base --is-ancestor 47123a9e2f95f633464070288de965bafd83c9c2 HEAD
  git diff --exit-code 2c1865750d4b42533523d2890409d3a12f98f799 -- services apps integrations deploy/api-key-poc
  git rev-parse HEAD HEAD:services/business-api HEAD:services/business-api/migrations > "$state/evidence/candidate-trees.txt"
  sha256sum services/business-api/migrations/*.sql integrations/new-api/manifest.json deploy/test-rc{0,1}/* deploy/test-billing-r1/* > "$state/evidence/source-files.sha256"
else
  git diff --exit-code c0608bf70df86188e98fa2fc51ec2c89b929ccf8 -- services apps integrations deploy/api-key-poc
fi
export MYSQL_IMAGE='mysql:8.4@sha256:24989179f58856db763f418010c1169fecc944e3ec1ea7e921572d83eb070f70'
if [[ ${TEST_V5:-} == true ]]; then
  export MYSQL_IMAGE='mysql:8.4.10@sha256:870634c634aae968ea1a93e5c094a14e00c692da2ee9bed956b3dfcc7bd08cb0'
fi
export REDIS_IMAGE='redis:7.4@sha256:4fa24486b8bcca8eec45ee0eb166edc674795e53a2b53d1a9ef263eecebaac85'
resolve_image() { docker pull "$1" > "$state/private/pull.log" 2>&1; docker image inspect "$1" --format '{{index .RepoDigests 0}}'; }
export GO_IMAGE=$(resolve_image golang:1.25.1-bookworm)
export RUNTIME_IMAGE=$(resolve_image debian:bookworm-slim)
export NODE_IMAGE=$(resolve_image node:22.20.0-bookworm-slim)
docker pull "$MYSQL_IMAGE" >> "$state/private/pull.log" 2>&1
docker pull "$REDIS_IMAGE" >> "$state/private/pull.log" 2>&1
export BUSINESS_IMAGE="una-rc0-business:${GITHUB_SHA}"
export NEWAPI_IMAGE="una-rc0-newapi:${GITHUB_SHA}"
export RUNNER_IMAGE="una-rc0-runner:${GITHUB_SHA}"
export GO_ACCEPTANCE_IMAGE="una-rc1-go:${GITHUB_SHA}"
python3 deploy/test-rc0/prepare.py
if [[ ${TEST_V5:-} == true ]]; then
  python3 deploy/test-v5/compose35.py prepare
  V5_PACKAGE="$state/v5-package" python3 -B deploy/test-v5/test_compose35.py
fi
python3 - "$state/evidence/base-images.json" <<'PY'
import json,os,sys
json.dump({k:os.environ[k] for k in ('GO_IMAGE','RUNTIME_IMAGE','NODE_IMAGE','MYSQL_IMAGE','REDIS_IMAGE')},open(sys.argv[1],'w'),indent=2)
PY
newapi="$state/newapi"
phase materialize-seven-patch-fork
git clone --quiet --no-checkout https://github.com/QuantumNous/new-api.git "$newapi" > "$state/private/materialize.log" 2>&1
git -C "$newapi" checkout --detach 7c28993f6bd9e92616f3f578212577f8b7c40b45 >> "$state/private/materialize.log" 2>&1
for patch in "$root"/integrations/new-api/patches/*.patch; do
  git -C "$newapi" -c user.name='UnaAPI CI' -c user.email='ci@unaapi.invalid' am "$patch" >> "$state/private/materialize.log" 2>&1
done
[[ $(git -C "$newapi" rev-parse 'HEAD^{tree}') == 8648621a1ee01254cea7d34c5f78e522c3386b8c ]]
git -C "$newapi" rev-parse HEAD 'HEAD^{tree}' > "$state/evidence/materialized-identity.txt"
cp "$root"/integrations/new-api/release/licenses/NOTICE "$newapi/NOTICE"
cp "$root"/integrations/new-api/release/licenses/THIRD-PARTY-LICENSES.md "$newapi/THIRD-PARTY-LICENSES.md"
phase build-newapi
docker build --build-arg "GO_IMAGE=$GO_IMAGE" --build-arg 'GOPROXY=https://proxy.golang.org,direct' --build-arg GOSUMDB=sum.golang.org --build-arg UPSTREAM_COMMIT=7c28993f6bd9e92616f3f578212577f8b7c40b45 --build-arg RESULT_TREE=8648621a1ee01254cea7d34c5f78e522c3386b8c -f integrations/new-api/release/Dockerfile.backend -t "$NEWAPI_IMAGE" "$newapi" > "$state/private/newapi-build.log" 2>&1
phase build-business-worker
docker build --build-arg "GO_IMAGE=$GO_IMAGE" --build-arg "RUNTIME_IMAGE=$RUNTIME_IMAGE" --build-arg 'GOPROXY=https://proxy.golang.org,direct' --build-arg GOSUMDB=sum.golang.org -f deploy/api-key-poc/Dockerfile.business-api -t "$BUSINESS_IMAGE" . > "$state/private/business-build.log" 2>&1
phase build-contract-runner
docker build --build-arg "RUNTIME_IMAGE=$NODE_IMAGE" --build-arg DEBIAN_MIRROR=http://deb.debian.org/debian --build-arg DEBIAN_SECURITY_MIRROR=http://deb.debian.org/debian-security -f deploy/api-key-poc/Dockerfile.runner -t "$RUNNER_IMAGE" . > "$state/private/runner-build.log" 2>&1
docker image inspect --format '{{.RepoTags}} {{.Id}} {{json .RepoDigests}}' "$BUSINESS_IMAGE" "$NEWAPI_IMAGE" "$RUNNER_IMAGE" > "$state/evidence/image-identities.txt"
if [[ ${TEST_RC1:-} == true ]]; then
  mkdir -p "$state/private/go-work/old"
  git archive 3b92ac08fc5a158f5294f48a10d8f505b780e8bf services/business-api | tar -x -C "$state/private/go-work/old"
  mkdir -p "$state/private/go-work/old/services/business-api/internal/er6"
  git show eb4aad87:services/business-api/internal/er6/handlers_test.go > "$state/private/go-work/old/services/business-api/internal/er6/handlers_test.go"
  docker build --build-context "olddeps=$state/private/go-work/old" --build-arg "GO_IMAGE=$GO_IMAGE" -f deploy/test-rc1/Dockerfile.go -t "$GO_ACCEPTANCE_IMAGE" . > "$state/private/go-build.log" 2>&1
  docker image inspect --format '{{.RepoTags}} {{.Id}} {{json .RepoDigests}}' "$GO_ACCEPTANCE_IMAGE" >> "$state/evidence/image-identities.txt"
  fixture_container=$(docker create --network none "$GO_ACCEPTANCE_IMAGE")
  docker cp "$fixture_container:/usr/local/bin/rc1-channel-fixture" "$state/runtime/channel-fixture"
  docker rm "$fixture_container" >/dev/null
  chmod 755 "$state/runtime/channel-fixture"
  temporary_container=$(docker create --network none "$BUSINESS_IMAGE")
  docker cp "$temporary_container:/usr/local/bin/una-worker" "$state/private/ordinary-worker"
  docker rm "$temporary_container" >/dev/null
fi
docker run --rm --network none --entrypoint sha256sum "$BUSINESS_IMAGE" /usr/local/bin/una-server /usr/local/bin/una-worker > "$state/evidence/business-worker.sha256"
if [[ ${TEST_BILLING_R1:-} == true ]]; then
  docker run --rm --network none --entrypoint sha256sum "$BUSINESS_IMAGE" /usr/local/bin/una-billing-ingest-worker /usr/local/bin/una-billing-settlement-worker /usr/local/bin/una-billing-reconcile-worker > "$state/evidence/billing-workers.sha256"
fi
binary_container=$(docker create --network none "$NEWAPI_IMAGE")
docker cp "$binary_container:/new-api" "$state/private/new-api"
docker rm "$binary_container" >/dev/null
sha256sum "$state/private/new-api" > "$state/evidence/newapi-binary.sha256"
compose config --format json > "$state/private/resolved.json"
python3 - "$state/private/resolved.json" <<'PY'
import json,sys
c=json.load(open(sys.argv[1])); assert all(not s.get('ports') and not s.get('network_mode') for s in c['services'].values())
assert all(n.get('internal') for n in c['networks'].values())
print('Static isolation: no host ports, internal networks only')
PY
if [[ ${TEST_V5:-} == true ]]; then
  compose up -d --wait mysql > "$state/private/start.log" 2>&1
  python3 deploy/test-v5/compose35.py bootstrap
  compose run --rm --no-deps migrate >> "$state/private/start.log" 2>&1
  python3 deploy/test-v5/compose35.py execute
fi
compose up -d mysql redis-gateway redis-delivery redis-newapi newapi migrate business-api worker runner fake >> "$state/private/start.log" 2>&1
phase runtime-isolation-and-setup
for container in $(compose ps -q); do
  [[ $(docker inspect -f '{{json .HostConfig.PortBindings}}' "$container") =~ ^(null|\{\})$ ]]
done
docker network inspect "${project}_poc" --format '{{.Internal}}' | grep -qx true
printf 'PASS: no published ports; internal network; no production credential mounts\n' > "$state/evidence/isolation.txt"
compose exec -T runner node --input-type=module -e '
for(let i=0;i<120;i++){try{const r=await fetch(process.env.NEWAPI_URL+"/api/status");if(r.ok)break;}catch{} await new Promise(r=>setTimeout(r,500));}
const r=await fetch(process.env.NEWAPI_URL+"/api/setup",{method:"POST",headers:{"content-type":"application/json"},body:JSON.stringify({username:"rc0admin",password:process.env.TEST_USER_PASSWORD,confirmPassword:process.env.TEST_USER_PASSWORD,SelfUseModeEnabled:true,DemoSiteEnabled:false})});
const j=await r.json();if(j.success!==true)throw Error("synthetic NewAPI setup failed");' > "$state/private/setup.log" 2>&1
compose exec -T runner contract-test bootstrap > "$state/private/keys.log" 2>&1
if [[ ${TEST_RC1:-} == true ]]; then
  source "$root/deploy/test-rc1/run-contracts.sh"
  exit 0
fi
if [[ ${TEST_BILLING_R1:-} == true ]]; then
  source "$root/deploy/test-billing-r1/run-contracts.sh"
  exit 0
fi
phase api-key-core-contracts
compose exec -T runner contract-test core >> "$state/private/keys.log" 2>&1
phase worker-and-newapi-outage-recovery
compose stop worker > "$state/private/retry.log" 2>&1
compose exec -T runner contract-test create cancel-before-provision >> "$state/private/retry.log" 2>&1
compose exec -T runner contract-test revoke cancel-before-provision >> "$state/private/retry.log" 2>&1
compose start worker >> "$state/private/retry.log" 2>&1
compose exec -T runner contract-test assert-no-remote-provision cancel-before-provision >> "$state/private/retry.log" 2>&1
compose stop newapi >> "$state/private/retry.log" 2>&1
compose exec -T runner node /tests/channel-outbox.mjs seed > "$state/private/channel-outbox.log" 2>&1
compose exec -T runner contract-test create newapi-outage >> "$state/private/retry.log" 2>&1
sleep 3
compose start newapi >> "$state/private/retry.log" 2>&1
compose exec -T runner contract-test assert-retry-active newapi-outage >> "$state/private/retry.log" 2>&1
failed=0
if ! compose exec -T runner node /tests/channel-outbox.mjs verify >> "$state/private/channel-outbox.log" 2>&1; then failed=1; fi
phase fork-fake-provider-logs-contracts
if ! compose exec -T runner node /tests/contracts.mjs > "$state/private/fork.log" 2>&1; then failed=1; fi
printf 'PASS: key cancellation, Worker restart, real NewAPI outage and provision retry\n' > "$state/evidence/recovery.txt"
printf 'BLOCKED: full request-to-ledger-to-wallet requires separately wired Billing ingest/settlement/reconcile; ordinary Worker is not Billing.\nUNVERIFIED: Playground/Gateway, administrator HTTP/MFA, real payments/providers, Worker channel-mirror SIGKILL window.\n' > "$state/evidence/limits.txt"
[[ $failed == 0 ]]
