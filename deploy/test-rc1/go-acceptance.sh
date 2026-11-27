#!/usr/bin/env bash
set -euo pipefail
[[ ${GITHUB_ACTIONS:-} == true && $(uname -s) == Linux ]]
if [[ ${TEST_V5:-} == true ]]; then
  [[ $(id -u) != 0 ]]
  printf 'acceptance_uid=%s acceptance_gid=%s\n' "$(id -u)" "$(id -g)"
  stat -c 'acceptance_work mode=%a uid=%u gid=%g' /work
fi
socat TCP-LISTEN:33414,bind=127.0.0.1,reuseaddr,fork TCP:mysql-er:3306 &
socat TCP-LISTEN:33317,bind=127.0.0.1,reuseaddr,fork TCP:mysql-er:3306 &
socat TCP-LISTEN:33415,bind=127.0.0.1,reuseaddr,fork TCP:redis-er:6379 &
mkdir -p /work/current
cp -a /source/services /work/current/
cp -a /source/deploy /work/current/
cd /work/current/services/business-api
export GOPROXY=off GOSUMDB=off
go version
go test -c -race -o /work/current.test ./internal/er6
(cd /work/old/services/business-api; go test -c -o /work/rollback.test ./internal/er6)
sha256sum /work/current.test /work/rollback.test /runtime/channel-fixture /fixed/new-api /fixed/ordinary-worker
export UNA_E_R6=1 UNA_E_R7=1 UNA_E_R5=1 UNA_E_R8=1 UNA_INIT_FIX=1 UNA_RC1_JOINT=1 CM_CONTRACT_R4=1
export RC1_NEWAPI_BINARY=/fixed/new-api ER6_OLD_BINARY=/work/rollback.test CM_WORKER_BINARY=/fixed/ordinary-worker
export S1_ISOLATED_MYSQL_DSN='root@tcp(127.0.0.1:33317)/s1_one_shot?parseTime=true&loc=UTC'
(cd internal/er6; /work/current.test -test.run '^TestCMR4|^TestCMR3(Serving|Consistent|Admission|Concurrent)|^TestInitial|^TestER8|^TestER7|^TestER6Keys$' -test.v -test.timeout 10m)
go test -race -p 1 ./internal/er5 -run '^TestER5' -count=1 -v -timeout 3m
go test -race -p 1 ./internal/billing/... ./internal/channeladmin/... ./internal/newapi/... -count=1 -v -timeout 5m
go test -race -p 1 ./internal/usercache/... ./internal/walletcache/... ./internal/outbox/... ./internal/gatewaycache/... ./internal/gatewaygate/... ./cmd/outbox-worker -count=1 -v -timeout 5m
go test -race -p 1 ./internal/adminauth/... ./internal/auth/... -count=1 -v -timeout 5m
go vet ./internal/auth/... ./internal/adminauth/... ./internal/usercache/... ./internal/walletcache/... ./internal/outbox/... ./internal/er6 ./cmd/outbox-worker
if [[ ${TEST_V5:-} == true ]]; then
  # Restore the shared four-order fixture; payment assertions stay unchanged.
  UNA_TASK_D_ISOLATED=1 go test -p 1 ./internal/isolation -run '^TestTaskDIsolated$/^(linux_process_kill_recovery|G_H_I_J_payment)$' -count=1 -v -timeout 3m
fi
