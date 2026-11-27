# Payment reconciliation image: compatible candidate build contract

This recipe belongs to the **existing independent payment reconciliation service**. It does not change its scheduler, payment rules, wallet, or production image. It does not prove how historical image `sha256:d4f770e855bff6b9856268726ae639f6adb4d603cb067c3f93aadaf9ad05201c` was built.

- Source: one explicitly approved immutable commit containing `cmd/payment-reconcile-worker`, `internal/payment/reconcile.go`, `internal/payment/mysqlrepo/reconcile.go` and the current recharge-code-aware payment/wallet code. Archive `services/business-api` and this Dockerfile from **that same commit** into a new temporary context. No working-tree files, ignored files, production `.env` or credentials enter the context. `76297adb7b75ddc1a55fce73197b290745e2dc18` is the historical scanner source only; it is unsafe for recharge-code orders and must not be used for this candidate.
- Toolchain: `go1.25.1` checked inside pinned `docker.io/library/golang@sha256:ec3aee34931da53a73bcbfcd7a60a510a65efb101821b1a589ccc489d0b3dbe8`.
- Runtime: `docker.io/library/debian@sha256:7b140f374b289a7c2befc338f42ebe6441b7ea838a042bbd5acbfca6ec875818`.
- Target: Linux/amd64, CGO disabled, `/usr/local/bin/payment-reconcile-worker`; `go.mod` and `go.sum` retained, `go mod download` uses the public Go proxy and checksum database, build uses `-mod=readonly`.
- Runtime contract: entrypoint retains the historical minute scheduler, 100-order keyset pages and 55-second page deadline; requires `MYSQL_DSN`, `YOUQIAN_CASHIER_URL_FILE`, `YOUQIAN_MD5_KEY_FILE`, `YOUQIAN_AGENT_NO`, and `YOUQIAN_MCH_NO`. Credential files are runtime mounts, never build inputs. There is no HTTP health endpoint; a running single process plus its scan/retry logs are the observable liveness signals. `-verify-order` is an explicit one-order mode that can credit funds, not a read-only health check or the service start command.

The scanner reads all-age `youqian_main` pending/paid orders through the current `orderColumns`/`scanOrder`, including `business_type`, `recharge_code_id` and `public_token_hash`. It calls the same `QueryOrderStatus` → `CreditPaidOrder` as the API. No separate wallet or expiry rule exists. Ordinary recharge stays `payment`/Recharge with order funds; code recharge stays `redemption_code`/Activity without order funds. Code disablement and recipient suspension do not suppress existing orders. Unknown/pending results remain retryable. Schema must include the complete approved migration chain through `0036_persistent_recharge_code.sql` before this binary starts; this build does not apply migrations.

Explicit Linux build commands, after approval of the final compatible source SHA:

```bash
set -euo pipefail
: "${SOURCE_COMMIT:?set approved full commit SHA}"
[[ $SOURCE_COMMIT =~ ^[0-9a-f]{40}$ ]]
test "$(git rev-parse "$SOURCE_COMMIT^{commit}")" = "$SOURCE_COMMIT"
context=$(mktemp -d)
git archive "$SOURCE_COMMIT" services/business-api deploy/payment-reconcile-worker/Dockerfile | tar -x -C "$context"
image="unaapi-payment-compatible:$SOURCE_COMMIT"
docker build --platform linux/amd64 --build-arg "SOURCE_COMMIT=$SOURCE_COMMIT" -f "$context/deploy/payment-reconcile-worker/Dockerfile" -t "$image" "$context"
test "$(docker image inspect -f '{{.Architecture}}' "$image")" = amd64
test "$(docker image inspect -f '{{index .Config.Labels "org.opencontainers.image.revision"}}' "$image")" = "$SOURCE_COMMIT"
test "$(docker image inspect -f '{{json .Config.Entrypoint}}' "$image")" = '["/usr/local/bin/payment-reconcile-worker"]'
```

Record archive/Dockerfile/module hashes, toolchain, image ID, extracted binary SHA-256 and test logs. The archived E-R2 workflow builds historical source and is **not** compatible-candidate evidence; do not re-enable or dispatch it. No workflow, registry push, container start or production deployment is authorized by this recipe.

Run only on isolated Linux with a fresh disposable database whose name starts `unaapi_p0_`, migrated through 0036 using the candidate `cmd/migrate`. Keep credentials outside logs. From `services/business-api`:

```bash
go test -race -count=1 ./cmd/payment-reconcile-worker ./internal/payment ./internal/payment/youqian
MYSQL_TEST_DSN="$ISOLATED_MYSQL_DSN" go test -race -count=1 ./internal/payment/mysqlrepo -run '^(TestScanUncredited|TestReconcileMySQLCodeAndRechargeAfterRestart|TestCommittedCodeRecoveryMySQL)'
go build -mod=readonly -trimpath -o "$EVIDENCE_DIR/payment-reconcile-worker" ./cmd/payment-reconcile-worker
```

New MySQL coverage uses synthetic gateways, real SQL scanning and the shared creditor: both funding types, local TTL elapsed, code disabled/recipient suspended, pending/unknown retry, recreated service/repository and concurrent settlement. Retain existing authenticated Youqian query/callback tests and isolated code integration tests.

`TestPaymentWorkerProcessSignedQueryRecovery` exercises the actual built worker executable with the unmodified fixed Youqian query URL. Run it separately in a root Linux test container with `--network none --add-host mgt.cardinfo.com.cn:127.0.0.1`, exclusive loopback port 443, and a **fresh** migrated `unaapi_p0_` database with no payment orders. Provide `MYSQL_TEST_DSN` and absolute `PAYMENT_WORKER_BINARY`; without these it skips. The test creates a temporary trusted TLS certificate for the fixed hostname, verifies real request signatures, signs pending/paid responses, simulates missing-data unknown, and restarts the executable between stages using SIGTERM. Disabled-code/expired-local-TTL orders remain pending until authenticated payment, then each funding type credits exactly once; a final restart scans zero orders. It checks wallet/ledger/outbox/funds provenance. Example inside that isolated container:

```bash
PAYMENT_WORKER_BINARY=/tmp/payment-reconcile-worker MYSQL_TEST_DSN="$PROCESS_ISOLATED_MYSQL_DSN" go test -count=1 ./cmd/payment-reconcile-worker -run '^TestPaymentWorkerProcessSignedQueryRecovery$' -v -timeout 2m
```

This checks graceful process restart, not abrupt death during a database commit. Exact-image zero-order startup, abrupt-crash recovery and image/binary identity remain separate release checks; historical D/E process tests alone do not prove new code-order behavior. Windows execution, real provider calls and production payment acceptance are outside these checks.

The candidate image ID and binary hash from CI identify that CI artifact only. A registry RepoDigest exists only after a registry push; none is asserted here. Record the Dockerfile SHA-256, `go.mod`/`go.sum` SHA-256, image ID and binary hash in the CI artifact. Do not compare the candidate image ID to the historical image ID as an equality gate.
