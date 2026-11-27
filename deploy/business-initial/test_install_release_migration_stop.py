"""Execute the installer's failure owner with shell doubles; no Docker or DB."""
import os
import json
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
import unittest


INSTALLER = Path(__file__).with_name("install-release.sh")
BASH = os.environ.get("BASH_TEST_BINARY") or shutil.which("bash")


class MigrationFailureStopTests(unittest.TestCase):
    def run_release(self, scenario, cleanup_failure=False):
        source = INSTALLER.read_text(encoding="utf-8")
        rollback = source[source.index("rollback() {"):source.index("\ntrap rollback ERR")]
        initialization = re.search(r"^migration_started=.*$", source, re.M)
        phase_start = source.index("compose up -d mysql redis-gateway redis-delivery redis-newapi newapi\n")
        phase_end = source.index("compose run --rm migrate\n", phase_start) + len("compose run --rm migrate\n")
        phase = source[phase_start:phase_end]
        script = """set -Eeuo pipefail
previous=previous
project=fixture
bootstrap_password_file=password
bootstrap_email_file=email
secure_delete() {
  printf 'delete:%s\\n' "$1" >> trace.txt
  return "$cleanup_failure"
}
restore_vhost() { printf 'restore_vhost\\n' >> trace.txt; }
gateway_compose() { printf 'gateway:%s\\n' "$*" >> trace.txt; }
docker() {
  printf 'docker:%s\\n' "$*" >> trace.txt
  if [[ "$*" == *'config --services'* ]]; then printf 'admin\\n'; fi
}
compose() {
  printf 'compose:%s\\n' "$*" >> trace.txt
  if [[ "$*" == 'run --rm migrate' && "$scenario" == migration ]]; then return 31; fi
}
"""
        script += f"scenario={scenario}\ncleanup_failure={int(cleanup_failure)}\n"
        script += (initialization.group(0) + "\n") if initialization else ""
        script += rollback + "\ntrap rollback ERR\n"
        if scenario == "before":
            script += "(exit 17)\n"
        else:
            script += phase
            if scenario == "late":
                script += "(exit 23)\n"
            else:
                script += "printf 'success\\n' >> trace.txt\n"
        with tempfile.TemporaryDirectory(prefix="unaapi-migration-stop-") as tmp:
            previous = Path(tmp, "previous")
            previous.mkdir()
            previous.joinpath("compose.env").write_text("fixture", encoding="utf-8")
            result = subprocess.run([BASH, "-s"], input=script, text=True,
                                    encoding="utf-8", capture_output=True, cwd=tmp)
            trace = Path(tmp, "trace.txt").read_text(encoding="utf-8")
        return result, trace

    def assert_stopped(self, scenario, expected, cleanup_failure=False):
        result, trace = self.run_release(scenario, cleanup_failure)
        self.assertEqual(result.returncode, expected, result.stderr)
        self.assertIn("SCHEMA_STATE_UNKNOWN", result.stderr)
        self.assertIn("delete:password\ndelete:email\n", trace)
        self.assertNotIn("restore_vhost", trace)
        self.assertNotIn("docker:", trace)
        self.assertNotIn("gateway:", trace)
        self.assertNotIn("success", trace)
        self.assertEqual(trace.count("compose:up -d"), 1)

    def test_migration_error_preserves_status_and_stops_service_rollback(self):
        self.assert_stopped("migration", 31)

    def test_late_error_keeps_migration_state_uncertain(self):
        self.assert_stopped("late", 23)

    def test_private_input_cleanup_error_does_not_replace_original_error(self):
        self.assert_stopped("late", 23, cleanup_failure=True)

    def test_before_migration_retains_previous_service_rollback(self):
        result, trace = self.run_release("before")
        self.assertEqual(result.returncode, 17, result.stderr)
        self.assertIn("restore_vhost", trace)
        self.assertIn("up -d --remove-orphans mysql", trace)
        self.assertNotIn("SCHEMA_STATE_UNKNOWN", result.stderr)

    def test_success_continues_without_rollback(self):
        result, trace = self.run_release("success")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("compose:run --rm migrate\nsuccess\n", trace)
        self.assertNotIn("delete:", trace)
        self.assertNotIn("restore_vhost", trace)


class OfflineCutoverTests(unittest.TestCase):
    def run_cutover(self, failed=""):
        source = INSTALLER.read_text(encoding="utf-8")
        start = source.index("  offline_check_running_images() {")
        end = source.index("\n  offline_cutover\n", start)
        script = r"""
set -Eeuo pipefail
release_dir=.
mkdir evidence
project=unaapi-business
offline_writers=(worker billing-ingest billing-settlement billing-reconcile)
declare -A offline_image_ids=([business]=sha256:business [fork]=sha256:fork [gateway]=sha256:gateway-index)
declare -A offline_platform_ids=([business]=sha256:business [fork]=sha256:fork [gateway]=sha256:gateway-platform)
services=(business-api worker billing-ingest billing-settlement billing-reconcile newapi gateway)
serving_query=serving
offline_fail() { echo "$*" >&2; exit 1; }
offline_check_tags() { echo tags; }
offline_check_reused() { echo reused; }
port_audits=0
offline_audit_ports() {
  port_audits=$((port_audits + 1))
  if [[ "$failed" == post_ports && "$port_audits" == 2 ]]; then offline_fail 'post-cutover port audit failed'; fi
}
offline_sql() {
  case "$1" in
    serving) if [[ "$1" == "$failed" ]]; then echo 1; else echo 0; fi ;;
    *information_schema.TABLES*) if [[ "$failed" == partial ]]; then echo 1; else echo 0; fi ;;
    *) if [[ "$failed" == ledger ]]; then echo 1; else echo 2; fi ;;
  esac
}
curl() {
  echo "http:$*" >> trace
  [[ "$*" == '-q -fsS --request GET --noproxy * --max-time 5 http://fixture/api/setup' ]] || return 85
  if [[ "$failed" == uninitialized ]]; then echo false; else echo true; fi
}
jq() { cat; }
compose() {
  echo "compose:$*" | head -n 1 >> trace
  case "${failed}:$*" in
    migration:*" migrate") return 31 ;;
    bootstrap:*" bootstrap-newapi "*) return 32 ;;
    smoke:*" smoke") return 33 ;;
    lost_worker:*"ps --status running -q billing-reconcile") return 0 ;;
    *:*" bootstrap-newapi "*) (NEWAPI_URL=http://fixture; eval "${@: -1}") ;;
    *:*"ps --status running -q "*) fake_container_id "${@: -1}" ;;
  esac
}
gateway_compose() {
  echo "gateway:$*" >> trace
  if [[ "$1" == ps ]]; then fake_container_id gateway; fi
}
fake_container_id() {
  local i
  for i in "${!services[@]}"; do
    if [[ "$1" == "${services[$i]}" ]]; then printf '%064d\n' "$i"; return; fi
  done
  return 88
}
docker() {
  [[ "$*" == 'container inspect --format '* && "$*" == *'{{.Image}}'* ]] || return 89
  local cid=${@: -1} svc stack=$project role=business image platform
  svc=${services[${cid: -1}]}
  case "$svc" in
    newapi) role=fork ;;
    gateway) role=gateway; stack=unaapi-gateway ;;
  esac
  image=${offline_image_ids[$role]}
  platform=${offline_platform_ids[$role]}
  case "$failed:$svc" in
    old_business:business-api|old_billing:billing-ingest) image=sha256:old ;;
    wrong_platform:gateway) platform=sha256:wrong-platform ;;
    wrong_project:worker) stack=another-project ;;
  esac
  printf 'running|%s|%s|%s|%s\n' "$stack" "$svc" "$image" "$platform"
}
"""
        with tempfile.TemporaryDirectory(prefix="unaapi-offline-stop-") as tmp:
            result = subprocess.run(
                [BASH, "-s"], input=script + f"\nfailed={failed}\n" + source[start:end]
                + "\noffline_cutover\necho end\n",
                text=True, encoding="utf-8", capture_output=True, cwd=tmp,
            )
            trace = Path(tmp, "trace")
            return result, trace.read_text(encoding="utf-8").splitlines() if trace.exists() else []

    def test_migration_failure_keeps_old_fork_and_workers_running(self):
        result, trace = self.run_cutover("migration")
        self.assertEqual(result.returncode, 31, result.stderr)
        self.assertIn("SCHEMA_STATE_UNKNOWN", result.stderr)
        self.assertEqual(trace, ["compose:run --rm --no-deps --pull never migrate"])

    def test_incomplete_ledger_stops_before_workers_or_fork(self):
        result, trace = self.run_cutover("ledger")
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertEqual(trace, ["compose:run --rm --no-deps --pull never migrate"])

    def test_partial_ddl_without_ledger_stops_before_migration(self):
        result, trace = self.run_cutover("partial")
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertIn("inspect partial migration before retry", result.stderr)
        self.assertEqual(trace, [])

    def test_existing_serving_must_be_off(self):
        result, trace = self.run_cutover("serving")
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertEqual(trace, [])

    def test_fork_readiness_failure_blocks_new_workers(self):
        result, trace = self.run_cutover("bootstrap")
        self.assertEqual(result.returncode, 32, result.stderr)
        self.assertEqual(len(trace), 4)
        self.assertIn("bootstrap-newapi", trace[-1])
        self.assertIn("migrations recorded", result.stderr)

    def test_uninitialized_fork_checks_get_once_and_stops(self):
        result, trace = self.run_cutover("uninitialized")
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertIn("initialization requires separate approval", result.stderr)
        self.assertEqual(len(trace), 5)
        self.assertIn("--request GET ", trace[-1])
        self.assertTrue(trace[-1].endswith("/api/setup"))

    def test_missing_billing_worker_blocks_current_switch(self):
        result, trace = self.run_cutover("lost_worker")
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertIn("expected one running candidate container: billing-reconcile", result.stderr)
        self.assertNotIn("end", result.stdout)
        self.assertTrue(trace[-1].endswith("ps --status running -q billing-reconcile"))

    def test_running_old_images_and_wrong_container_identity_block_current_switch(self):
        for scenario, service in (("old_business", "business-api"), ("old_billing", "billing-ingest"),
                                  ("wrong_platform", "gateway"), ("wrong_project", "worker")):
            with self.subTest(scenario=scenario):
                result, _ = self.run_cutover(scenario)
                self.assertEqual(result.returncode, 1, result.stderr)
                self.assertIn(f"running candidate identity mismatch: {service}", result.stderr)
                self.assertIn("tags\n", result.stdout)
                self.assertNotIn("end", result.stdout)

    def test_smoke_failure_stops_before_completion(self):
        result, trace = self.run_cutover("smoke")
        self.assertEqual(result.returncode, 33, result.stderr)
        self.assertNotIn("end", result.stdout)
        self.assertIn("smoke", trace[-1])

    def test_post_cutover_port_drift_stops_before_smoke_and_current(self):
        result, trace = self.run_cutover("post_ports")
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertIn("post-cutover port audit failed", result.stderr)
        self.assertNotIn("end", result.stdout)
        self.assertTrue(trace[-1].endswith("gateway"))

    def test_unverified_live_callback_route_stops_before_reading_archive(self):
        result = subprocess.run(
            [BASH, INSTALLER.as_posix(), "candidate", "absent.tar.gz", "a" * 40,
             "--images", "absent-images", "b" * 64, "runtime.env"],
            text=True, capture_output=True,
        )
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertIn("LIVE_ROUTE_NOT_VERIFIED", result.stderr)

    def test_explicit_cutover_order_bypasses_compose_dependencies(self):
        result, trace = self.run_cutover()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(trace[:3], [
            "compose:run --rm --no-deps --pull never migrate",
            "compose:--profile billing-candidate stop -t 60 worker billing-ingest billing-settlement billing-reconcile",
            "compose:up -d --no-deps --no-build --pull never newapi",
        ])
        self.assertIn("run --rm --no-deps --pull never --entrypoint /bin/bash bootstrap-newapi", trace[3])
        self.assertEqual(trace[4:], [
            "http:-q -fsS --request GET --noproxy * --max-time 5 http://fixture/api/setup",
            "compose:--profile billing-candidate up -d --no-deps --no-build --pull never business-api worker billing-ingest billing-settlement billing-reconcile console admin",
            "gateway:up -d --no-deps --no-build --pull never gateway",
            "compose:--profile smoke run --rm --no-deps --pull never smoke",
            "compose:--profile billing-candidate ps --status running -q business-api",
            "compose:--profile billing-candidate ps --status running -q worker",
            "compose:--profile billing-candidate ps --status running -q billing-ingest",
            "compose:--profile billing-candidate ps --status running -q billing-settlement",
            "compose:--profile billing-candidate ps --status running -q billing-reconcile",
            "compose:--profile billing-candidate ps --status running -q newapi",
            "gateway:ps --status running -q gateway",
            "compose:--profile billing-candidate ps",
        ])

    def check_runtime(self, tmp, *, identity_change=None, include_port=True, mounted_worker_credential=None):
        source = INSTALLER.read_text(encoding="utf-8")
        start = source.index("\nimport json, pathlib, subprocess, sys\n")
        end = source.index("\nPY\n", start)
        hmac = dict(UNAAPI_KEY_HMAC_SECRET="synthetic-hmac", UNAAPI_KEY_HMAC_VERSION="v2")
        previous = dict(UNAAPI_KEY_HMAC_PREVIOUS_SECRET="synthetic-previous", UNAAPI_KEY_HMAC_PREVIOUS_VERSION="v1")
        business = dict(hmac, **previous, MYSQL_DSN="mysql", REDIS_URL="redis", API_KEY_DELIVERY_REDIS_URL="delivery",
                        JWT_SECRET="synthetic-jwt", AUTH_CODE_SECRET="synthetic-auth-code",
                        ADMIN_JWT_SECRET="synthetic-admin-jwt", BFF_METADATA_SECRET="synthetic-console",
                        ADMIN_BFF_METADATA_SECRET="synthetic-admin")
        fork = dict(SQL_DSN="mysql-fork", REDIS_CONN_STRING="redis-fork", SESSION_SECRET="synthetic-session",
                    UNA_INTERNAL_PROVISION_TOKEN="synthetic-machine", UNA_TOKEN_RECOVERY_KEK_B64="synthetic-kek",
                    UNA_TOKEN_RECOVERY_KEK_VERSION="initial-v1")
        machine = dict(NEWAPI_INTERNAL_MACHINE_CREDENTIAL="synthetic-machine")
        env = {"business-api": business, "worker": dict(hmac, **machine), "billing-ingest": machine,
               "billing-reconcile": machine, "newapi": fork, "gateway": dict(hmac, **previous),
               "console": {"BFF_METADATA_SECRET": business["BFF_METADATA_SECRET"]},
               "admin": {"ADMIN_BFF_METADATA_SECRET": business["ADMIN_BFF_METADATA_SECRET"]}}
        services = {name: {"environment": value} for name, value in env.items() if name != "gateway"}
        services["migrate"] = {"environment": {"MYSQL_DSN": business["MYSQL_DSN"]}}
        if include_port:
            services["business-api"]["ports"] = [{"target": 8081, "host_ip": "127.0.0.1", "published": "18082"}]
        live_port = {"8081/tcp": [{"HostIp": "127.0.0.1", "HostPort": "18082"}]}
        live = {service: values.copy() for service, values in env.items()}
        program = source[start:end]
        if mounted_worker_credential is not None:
            live["worker"]["NEWAPI_INTERNAL_MACHINE_CREDENTIAL_FILE"] = "/run/secrets/machine"
            program = f"""
import subprocess
def fixture_docker(args, *, stderr):
    assert args == ["docker", "exec", "worker", "cat", "--", "/run/secrets/machine"]
    assert stderr == subprocess.DEVNULL
    return {mounted_worker_credential!r}
subprocess.check_output = fixture_docker
""" + program
        path = Path(tmp, "machine")
        path.write_bytes(b"synthetic-machine\n")
        if identity_change:
            service, key = identity_change
            if service == "planned-file":
                path.write_bytes(b"private-mismatch-marker")
            else:
                live[service][key] = "private-mismatch-marker"
        files = [Path(tmp, str(i)) for i in range(4)]
        files[0].write_text(json.dumps({"services": services, "secrets": {"newapi-machine-credential": {"file": str(path)}}}), encoding="utf-8")
        files[1].write_text(json.dumps({"services": {"gateway": {"environment": env["gateway"]}}}), encoding="utf-8")
        files[2].write_text("".join(json.dumps([f"{key}={value}" for key, value in values.items()]) + "\n"
                                    for values in live.values()), encoding="utf-8")
        files[3].write_text(json.dumps(live_port) + "\nnull\nnull\nnull\nnull\n", encoding="utf-8")
        return subprocess.run([sys.executable, "-", *map(str, files), *env],
                              input=program, text=True, capture_output=True)

    def test_live_loopback_binding_must_be_preserved(self):
        with tempfile.TemporaryDirectory(prefix="unaapi-offline-ports-") as tmp:
            result = self.check_runtime(tmp, include_port=False)
            self.assertEqual(result.returncode, 1, result.stderr)
            self.assertIn("business-api published ports differ", result.stderr)
            result = self.check_runtime(tmp)
            self.assertEqual(result.returncode, 0, result.stderr)

    def test_identity_drift_is_rejected_without_echoing_secrets(self):
        cases = (
            ("business-api", "UNAAPI_KEY_HMAC_SECRET"), ("gateway", "UNAAPI_KEY_HMAC_PREVIOUS_SECRET"),
            ("worker", "UNAAPI_KEY_HMAC_VERSION"), ("worker", "UNAAPI_KEY_HMAC_PREVIOUS_VERSION"),
            ("business-api", "JWT_SECRET"), ("newapi", "SESSION_SECRET"),
            ("newapi", "UNA_INTERNAL_PROVISION_TOKEN"), ("worker", "NEWAPI_INTERNAL_MACHINE_CREDENTIAL"),
            ("billing-ingest", "NEWAPI_INTERNAL_MACHINE_CREDENTIAL"), ("planned-file", "newapi-machine-credential"),
        )
        with tempfile.TemporaryDirectory(prefix="unaapi-offline-identity-") as tmp:
            for service, key in cases:
                with self.subTest(service=service, key=key):
                    result = self.check_runtime(tmp, identity_change=(service, key))
                    self.assertEqual(result.returncode, 1, result.stderr)
                    self.assertIn("planned NewAPI machine identity" if service == "planned-file" else f"{service} {key}", result.stderr)
                    self.assertNotIn("private-mismatch-marker", result.stdout + result.stderr)
                    self.assertNotIn("synthetic-", result.stdout + result.stderr)

    def test_mounted_machine_credential_takes_precedence_over_matching_env(self):
        with tempfile.TemporaryDirectory(prefix="unaapi-offline-machine-file-") as tmp:
            result = self.check_runtime(tmp, mounted_worker_credential=b"synthetic-machine\n")
            self.assertEqual(result.returncode, 0, result.stderr)
            result = self.check_runtime(tmp, mounted_worker_credential=b"private-mismatch-marker\n")
            self.assertEqual(result.returncode, 1, result.stderr)
            self.assertIn("worker NEWAPI_INTERNAL_MACHINE_CREDENTIAL differs", result.stderr)
            self.assertNotIn("private-mismatch-marker", result.stdout + result.stderr)

    def test_port_audit_allows_only_the_four_exact_loopback_bindings(self):
        source = INSTALLER.read_text(encoding="utf-8")
        start = source.index("  offline_audit_ports() {")
        end = source.index("  offline_cutover() {", start)
        script = r"""
set -Eeuo pipefail
project=unaapi-business
offline_fail() { echo "$*" >&2; exit 1; }
docker() {
  if [[ "$*" == *project=unaapi-gateway* ]]; then
    echo 'gateway|80/tcp, 127.0.0.1:18081->8080/tcp'
    return
  fi
  echo 'console|127.0.0.1:13000->3000/tcp'
  echo 'admin|127.0.0.1:14000->3000/tcp'
  echo 'mysql|3306/tcp, 33060/tcp'
  case "$1" in ps) ;; *) return 85 ;; esac
  case "$scenario" in
    public) echo 'business-api|0.0.0.0:18082->8081/tcp' ;;
    missing) ;;
    *) echo 'business-api|127.0.0.1:18082->8081/tcp' ;;
  esac
  if [[ "$scenario" == extra ]]; then echo 'worker|127.0.0.1:18083->8081/tcp'; fi
}
"""
        for scenario in ("ok", "public", "missing", "extra"):
            with self.subTest(scenario=scenario):
                result = subprocess.run(
                    [BASH, "-s"], input=script + source[start:end] + f"\nscenario={scenario}\noffline_audit_ports\n",
                    text=True, capture_output=True,
                )
                self.assertEqual(result.returncode, int(scenario != "ok"), result.stderr)


if __name__ == "__main__":
    if not BASH:
        raise SystemExit("Bash required; set BASH_TEST_BINARY")
    unittest.main(verbosity=2)
