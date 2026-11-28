"""Linux only: execute the complete gateway installer against command doubles."""
import os
from pathlib import Path
import shutil
import subprocess
import tarfile
import tempfile
import unittest


INSTALLER = Path(__file__).with_name("install-gateway-upgrade.sh")
BASH = shutil.which("bash")


@unittest.skipUnless(os.name == "posix" and BASH, "isolated Linux required")
class GatewayRollbackTests(unittest.TestCase):
    def exercise(self, scenario):
        with tempfile.TemporaryDirectory(prefix="unaapi-gateway-rollback-") as tmp:
            tmp = Path(tmp)
            root = tmp / "release-root"
            old = root / "releases" / "previous"
            old.mkdir(parents=True)
            (old / "compose.env").write_text("old", encoding="utf-8")
            (root / "current").symlink_to(old)
            vhost = tmp / "nginx.conf"
            vhost.write_text("old vhost", encoding="utf-8")
            source = tmp / "source"
            for name in ("business-initial/fixture.sh", "business-initial/docker-compose.yml", "openresty/production/docker-compose.runtime.yml", "nginx-example.conf"):
                target = source / "deploy" / name
                target.parent.mkdir(parents=True, exist_ok=True)
                target.write_text("candidate", encoding="utf-8")
            (old / "repo").mkdir()
            shutil.copytree(source / "deploy", old / "repo" / "deploy")
            archive = tmp / "source.tar.gz"
            with tarfile.open(archive, "w:gz") as tar:
                tar.add(source / "deploy", arcname="deploy")
            script = tmp / "installer.sh"
            script.write_text(INSTALLER.read_text(encoding="utf-8"), encoding="utf-8")
            fake = tmp / "bin"
            fake.mkdir()
            commands = {
                "docker": r'''#!/usr/bin/env bash
set -eu
printf '%s\n' "$*" >> "$TRACE"
case "$*" in
  *'config --quiet'*) exit 0;;
  *'ps -aq'*) exit 0;;
  *'ps --filter name='*) printf 'unaapi-gateway-gateway-1|127.0.0.1:18081->8080/tcp\n'; exit 0;;
  *'up -d --force-recreate gateway'*)
    if [[ "$*" == *'/previous/'* ]]; then
      [[ "$SCENARIO" != rollback_failure ]] || exit 42
    elif [[ "$SCENARIO" == candidate_failure || "$SCENARIO" == rollback_failure ]]; then exit 31; fi;;
  *'up -d --no-deps worker'*)
    if [[ "$*" == *'/previous/'* ]]; then
      touch "$TRACE.worker"
      [[ "$SCENARIO" != old_epoch_stale ]] || exit 0
    fi
    epoch=7; [[ ! -f "$TRACE.epoch" ]] || epoch=$(cat "$TRACE.epoch")
    printf '%s' "$((epoch+1))" > "$TRACE.epoch";;
  *'exec -T redis-gateway'*'GET una:gateway_cache:ready'*)
    if [[ "$SCENARIO" != old_ready_failure || "$*" != *'/previous/'* ]]; then printf ready; fi; exit 0;;
  *'exec -T redis-gateway'*'GET una:gateway_cache:epoch'*)
    if [[ -f "$TRACE.epoch" ]]; then cat "$TRACE.epoch"; else printf 7; fi; exit 0;;
esac
''',
                "curl": r'''#!/usr/bin/env bash
if [[ "$SCENARIO" != success && "$*" == *'127.0.0.1:8080/'* ]]; then printf 500; else printf 401; fi
''',
                "nginx": "#!/usr/bin/env bash\nexit 0\n",
                "systemctl": "#!/usr/bin/env bash\n[[ $1 != is-active ]] || printf active\nexit 0\n",
                "sleep": "#!/usr/bin/env bash\nexit 0\n",
            }
            for name, value in commands.items():
                path = fake / name
                path.write_text(value, encoding="utf-8")
                path.chmod(0o755)
            trace = tmp / "trace"
            env = dict(os.environ, PATH=f"{fake}:{os.environ['PATH']}", TRACE=str(trace), SCENARIO=scenario, UNAAPI_INSTALL_ROOT=str(root), UNAAPI_NGINX_VHOST_PATH=str(vhost), UNAAPI_PUBLIC_ORIGIN="http://127.0.0.1:8080", UNAAPI_PUBLIC_HOST="127.0.0.1")
            result = subprocess.run([BASH, str(script), "candidate", str(archive), "0" * 40], env=env, text=True, capture_output=True, timeout=30)
            calls = trace.read_text(encoding="utf-8")
            if scenario == "success":
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertEqual((root / "current").resolve().name, "candidate")
                self.assertNotIn("ROLLBACK", result.stderr)
                return
            self.assertNotEqual(result.returncode, 0)
            if scenario in ("candidate_failure", "rollback_failure"):
                self.assertEqual(result.returncode, 31, result.stderr)
            self.assertEqual((root / "current").resolve(), old)
            self.assertEqual(vhost.read_text(encoding="utf-8"), "old vhost")
            self.assertIn(f"--env-file {old}/compose.env -f {old}/repo/deploy/openresty/production/docker-compose.runtime.yml up -d --force-recreate gateway", calls)
            self.assertIn(f"--env-file {old}/compose.env -f {old}/repo/deploy/business-initial/docker-compose.yml up -d --no-deps worker", calls)
            evidence = root / "releases" / "candidate" / "evidence" / "rollback.log"
            self.assertTrue(evidence.exists())
            failed = scenario in ("rollback_failure", "old_ready_failure", "old_epoch_stale")
            self.assertIn(f"rollback_failed={int(failed)}", evidence.read_text(encoding="utf-8"))
            self.assertIn("ROLLBACK_FAILED" if failed else "ROLLBACK_RESTORED", result.stderr)

    def test_candidate_start_failure_restores_previous_gateway(self):
        self.exercise("candidate_failure")

    def test_late_failure_restores_vhost_worker_and_gateway(self):
        self.exercise("public_failure")

    def test_failed_gateway_restore_is_visible(self):
        self.exercise("rollback_failure")

    def test_restored_worker_not_ready_is_not_reported_as_restored(self):
        self.exercise("old_ready_failure")

    def test_success_does_not_rollback(self):
        self.exercise("success")

    def test_candidate_ready_is_not_mistaken_for_old_worker_rebuild(self):
        self.exercise("old_epoch_stale")


if __name__ == "__main__":
    unittest.main()
