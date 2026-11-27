"""Linux runner tests for the new package boundary; never starts Docker or SQL."""
import importlib.util
import json
import os
from pathlib import Path
import shutil
import subprocess
import tarfile
import io
import re
import runpy
import sqlite3
import sys
import tempfile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location("compose35", Path(__file__).with_name("compose35.py"))
bridge = importlib.util.module_from_spec(spec)
spec.loader.exec_module(bridge)


class PackageBoundaryTests(unittest.TestCase):
    def setUp(self):
        self.directory = tempfile.TemporaryDirectory(prefix="v5-package-test-")
        self.addCleanup(self.directory.cleanup)
        self.package = Path(self.directory.name) / "package"
        shutil.copytree(os.environ["V5_PACKAGE"], self.package)

    def test_real_frozen_package(self):
        self.assertEqual(len(bridge.verify_package(self.package)["migration_manifest"]), 37)

    def test_binary_change_is_rejected(self):
        binary = self.package / "migrator"
        binary.chmod(0o600)
        binary.write_bytes(binary.read_bytes() + b"changed")
        with self.assertRaises(AssertionError):
            bridge.verify_package(self.package)

    def test_modified_sql_and_receipt_cannot_redefine_fixed_source(self):
        name = "0001_auth_foundation.sql"
        sql = self.package / "migrations" / name
        sql.write_bytes(sql.read_bytes() + b"\n-- modified\n")
        receipt_path = self.package / "package.json"
        receipt = json.loads(receipt_path.read_text())
        receipt["migration_manifest"][name] = bridge.hashlib.sha256(sql.read_bytes()).hexdigest()
        receipt_path.write_text(json.dumps(receipt))
        with self.assertRaises(AssertionError):
            bridge.verify_package(self.package)

    def test_extra_execution_sql_is_rejected(self):
        (self.package / "only35" / "9999_extra.sql").write_text("SELECT 1;")
        with self.assertRaises(AssertionError):
            bridge.verify_package(self.package)

    def test_non_linux_stops_before_docker(self):
        with patch.object(bridge.sys, "platform", "win32"), patch.object(bridge, "docker") as docker:
            with self.assertRaises(AssertionError):
                bridge.run("execute")
            docker.assert_not_called()


class PermissionDiagnosticTests(unittest.TestCase):
    def setUp(self):
        self.directory = tempfile.TemporaryDirectory(prefix="v61-permission-test-")
        self.addCleanup(self.directory.cleanup)
        self.package = Path(self.directory.name) / "package"
        self.package.mkdir()
        for name in ("only35", "migrations"):
            (self.package / name).mkdir()
        (self.package / "migrator").write_bytes(b"synthetic executable fixture")
        self.image = {"Id": "synthetic-image", "Os": "linux", "Architecture": "amd64", "RepoDigests": ["synthetic-digest"], "Config": {"User": ""}}

    def member(self, name, mode, kind=tarfile.DIRTYPE):
        member = tarfile.TarInfo(name)
        member.mode, member.type = mode, kind
        return member

    def test_data_filter_discards_archived_directory_mode(self):
        member = self.member(".", 0o755)
        self.assertIsNone(tarfile.data_filter(member, str(self.package)).mode)
        self.assertEqual(bridge.package_member(member, str(self.package)).mode, 0o755)

    def test_binary_execute_contract_preserved_and_missing_execute_rejected(self):
        member = self.member("migrator", 0o555, tarfile.REGTYPE)
        self.assertEqual(bridge.package_member(member, str(self.package)).mode & 0o111, 0o111)
        with self.assertRaisesRegex(tarfile.FilterError, "binary_mode"):
            bridge.package_member(self.member("migrator", 0o644, tarfile.REGTYPE), str(self.package))

    def test_untraversable_or_writable_archive_directory_is_rejected(self):
        for mode in (0o700, 0o644, 0o777):
            with self.subTest(mode=mode), self.assertRaises(tarfile.FilterError):
                bridge.package_member(self.member("only35", mode), str(self.package))

    def test_path_escape_and_links_remain_rejected(self):
        with self.assertRaises(tarfile.FilterError):
            bridge.package_member(self.member("../outside", 0o755), str(self.package))
        with self.assertRaises(tarfile.FilterError):
            bridge.package_member(self.member("link", 0o755, tarfile.SYMTYPE), str(self.package))

    @unittest.skipUnless(os.name == "posix", "Actual POSIX umask/permissions require Linux; not simulated as PASS")
    def test_real_posix_extraction_under_umask077_preserves_directory_traversal(self):
        raw = io.BytesIO()
        with tarfile.open(fileobj=raw, mode="w") as archive:
            archive.addfile(self.member(".", 0o755))
            archive.addfile(self.member("only35", 0o755))
            binary = self.member("migrator", 0o555, tarfile.REGTYPE)
            binary.size = 7
            archive.addfile(binary, io.BytesIO(b"fixture"))
        previous = os.umask(0o077)
        try:
            for name, filtering, expected in (("old", "data", 0o700), ("fixed", bridge.package_member, 0o755)):
                dest = Path(self.directory.name) / name
                dest.mkdir()
                with tarfile.open(fileobj=io.BytesIO(raw.getvalue())) as archive:
                    archive.extractall(dest, filter=filtering)
                self.assertEqual(bridge.stat.S_IMODE(dest.stat().st_mode), expected)
                self.assertEqual(bridge.stat.S_IMODE((dest / "only35").stat().st_mode), expected)
                self.assertEqual((dest / "migrator").read_bytes(), b"fixture")
        finally:
            os.umask(previous)

    def snapshot(self, image=None, name=None):
        mountinfo = "1 0 0:1 / " + self.package.as_posix().replace(" ", "\\040") + " rw,nosuid - ext4 synthetic rw,noexec\n"
        with patch.object(bridge.Path, "read_text", return_value=mountinfo):
            return bridge.runtime_snapshot(self.package, self.image if image is None else image, name)

    def test_host_mount_flags_and_modes_observed_without_secret_options(self):
        result = self.snapshot()
        self.assertEqual(result["host_mount"]["status"], "OBSERVED")
        self.assertIn("noexec", result["host_mount"]["flags"])
        self.assertIn("mode", result["paths"]["binary"])
        self.assertEqual(result["process_identity"]["status"], "NOT_RUN")

    def test_unreadable_host_permissions_are_unknown(self):
        with patch.object(bridge.Path, "lstat", side_effect=PermissionError("DSN=secret")):
            result = self.snapshot()
        self.assertEqual(result["paths"]["binary"]["status"], "UNKNOWN")
        self.assertEqual(result["status"], "PARTIAL")
        self.assertNotIn("DSN=secret", json.dumps(result))

    def test_missing_image_user_is_partial(self):
        image = dict(self.image)
        image.pop("Config")
        result = self.snapshot(image)
        self.assertIsNone(result["image_user"])
        self.assertEqual(result["status"], "PARTIAL")

    def test_missing_image_identity_or_mount_metadata_is_unknown(self):
        image = dict(self.image)
        image.pop("Id")
        self.assertEqual(self.snapshot(image)["status"], "PARTIAL")
        with patch.object(bridge.Path, "read_text", side_effect=PermissionError("secret")):
            result = bridge.runtime_snapshot(self.package, self.image)
        self.assertEqual(result["host_mount"]["status"], "UNKNOWN")
        self.assertNotIn("secret", json.dumps(result))

    def test_container_inspect_failure_is_unknown_and_safe(self):
        with patch.object(bridge, "docker", side_effect=RuntimeError("password=secret")):
            result = self.snapshot(name="synthetic-container")
        self.assertEqual(result["container"]["status"], "UNKNOWN")
        self.assertNotIn("password=secret", json.dumps(result))

    def test_container_whitelist_excludes_environment_and_bind_secrets(self):
        container = {"Image": "synthetic-image", "Path": "/release/migrator", "Args": ["-dir", "/release/only35"],
            "Config": {"User": "1234", "WorkingDir": "/", "Env": ["MYSQL_DSN=secret"]},
            "HostConfig": {"ReadonlyRootfs": True, "CapDrop": ["ALL"], "SecurityOpt": ["no-new-privileges:true"], "Binds": ["secret"]},
            "Mounts": [{"Type": "bind", "Source": str(self.package), "Destination": "/release", "RW": False}]}
        with patch.object(bridge, "docker", return_value=json.dumps([container]).encode()):
            result = self.snapshot(name="synthetic-container")
        self.assertEqual(result["container"]["user"], "1234")
        self.assertTrue(result["container"]["mounts"][0]["source_matches_package"])
        self.assertNotIn("secret", json.dumps(result))
        container["Mounts"] = []
        with patch.object(bridge, "docker", return_value=json.dumps([container]).encode()):
            self.assertEqual(self.snapshot(name="synthetic-container")["status"], "PARTIAL")


class DiagnosticTests(unittest.TestCase):
    def setUp(self):
        self.directory = tempfile.TemporaryDirectory(prefix="v6-diagnostic-test-")
        self.addCleanup(self.directory.cleanup)
        self.state = Path(self.directory.name) / "test-rc0"
        for name in ("private", "runtime", "evidence"):
            (self.state / name).mkdir(parents=True)
        self.env = patch.dict(os.environ, RUNNER_TEMP=self.directory.name)
        self.env.start()
        self.addCleanup(self.env.stop)
        bridge.save(self.state, "v5-resource-inventory.json", {"project": "synthetic-project", "status": "COMPLETE", "volumes": {}})

    def read(self, name):
        return json.loads((self.state / "evidence" / name).read_text())

    def execute(self, code=1, stderr=b"synthetic migration failure", query=None):
        child = subprocess.CompletedProcess([], code, b"", stderr)
        return bridge.execute_observed(self.state, lambda: child, query or (lambda sql: []))

    def test_failure_persists_outcome_before_observing_and_raises(self):
        def query(sql):
            self.assertEqual(self.read("v5-outcome.json")["exit_code"], 1)
            self.assertEqual(self.read("v5-after.json")["status"], "NOT_COMPLETED")
            return []
        with self.assertRaisesRegex(RuntimeError, "failed_exit_1"):
            self.execute(query=query)
        self.assertEqual(self.read("v5-after.json")["status"], "COMPLETE")
        self.assertEqual(self.read("v5-after.json")["registrations"], [])

    def test_success_keeps_existing_observation_shape(self):
        after = self.execute(code=0)
        self.assertEqual(after["status"], "COMPLETE")
        self.assertEqual(after["attempts"], [])
        self.assertEqual(self.read("v5-outcome.json")["evidence_status"], "COMPLETE")

    def test_long_stderr_private_cap_and_full_hash(self):
        raw = b"a" * (bridge.LOG_LIMIT + 100)
        with self.assertRaises(RuntimeError):
            self.execute(stderr=raw)
        outcome = self.read("v5-outcome.json")
        self.assertEqual(outcome["stderr_bytes"], len(raw))
        self.assertTrue(outcome["stderr_truncated"])
        self.assertEqual(outcome["stderr_sha256"], bridge.hashlib.sha256(raw).hexdigest())
        self.assertEqual((self.state / "private/v5-migrator-stderr.log").stat().st_size, bridge.LOG_LIMIT)

    def test_observation_error_is_separate_and_other_queries_continue(self):
        def query(sql):
            if "schema_migrations ORDER" in sql:
                raise RuntimeError("password=do-not-save")
            return [["observed"]]
        with self.assertRaisesRegex(RuntimeError, "failed_exit_1"):
            self.execute(query=query)
        after = self.read("v5-after.json")
        self.assertEqual(after["status"], "PARTIAL")
        self.assertIsNone(after["registrations"])
        self.assertEqual(after["attempts"], [["observed"]])
        self.assertEqual(after["observations"]["registrations"]["error_type"], "RuntimeError")
        self.assertNotIn("do-not-save", json.dumps(after))
        self.assertEqual(self.read("v5-outcome.json")["exit_code"], 1)

    def test_observation_failure_cannot_make_exit_zero_pass(self):
        with self.assertRaisesRegex(RuntimeError, "evidence_incomplete"):
            self.execute(code=0, query=lambda sql: (_ for _ in ()).throw(OSError("private DSN")))

    def test_write_failure_does_not_mask_child_failure(self):
        save = bridge.save
        def fail_after(state, name, value):
            if name == "v5-after.json":
                raise PermissionError("secret")
            return save(state, name, value)
        with patch.object(bridge, "save", side_effect=fail_after), self.assertRaisesRegex(RuntimeError, "failed_exit_1"):
            self.execute()
        outcome = self.read("v5-outcome.json")
        self.assertEqual(outcome["exit_code"], 1)
        self.assertEqual(outcome["evidence_status"], "PARTIAL")
        self.assertNotIn("secret", json.dumps(outcome))

    def test_permission_diagnostic_failure_does_not_mask_migrator_exit(self):
        child = subprocess.CompletedProcess([], 17, b"", b"synthetic failure")
        def diagnose():
            raise OSError("DSN=secret")
        with self.assertRaisesRegex(RuntimeError, "failed_exit_17"):
            bridge.execute_observed(self.state, lambda: child, lambda sql: [], diagnose)
        result = self.read("v5-outcome.json")
        self.assertEqual(result["exit_code"], 17)
        self.assertEqual(result["evidence_status"], "PARTIAL")
        self.assertNotIn("DSN=secret", json.dumps(result))

    def test_partial_runtime_evidence_cannot_pass_or_mask_original_failure(self):
        for code in (0, 17):
            with self.subTest(code=code):
                child = subprocess.CompletedProcess([], code, b"", b"")
                with self.assertRaisesRegex(RuntimeError, "evidence_incomplete" if code == 0 else "failed_exit_17"):
                    bridge.execute_observed(self.state, lambda: child, lambda sql: [], lambda: {"status": "PARTIAL", "container": {"status": "UNKNOWN"}})
                self.assertEqual(self.read("v5-outcome.json")["exit_code"], code)
                self.assertEqual(self.read("v5-outcome.json")["evidence_status"], "PARTIAL")
                self.assertEqual(self.read("v5-runtime-after.json")["status"], "PARTIAL")

    def test_timeout_still_observes_and_never_reports_server_stopped(self):
        def invoke():
            raise subprocess.TimeoutExpired("synthetic", 600, output=b"partial", stderr=b"error")
        with self.assertRaisesRegex(RuntimeError, "UNKNOWN_TIMEOUT"):
            bridge.execute_observed(self.state, invoke, lambda sql: [])
        self.assertEqual(self.read("v5-after.json")["status"], "COMPLETE")
        self.assertIsNone(self.read("v5-outcome.json")["exit_code"])
        self.assertFalse(self.read("v5-outcome.json")["output_complete"])

    def test_secrets_are_private_until_sanitized(self):
        password = "synthetic-password-123456"
        dsn = "s4v5:" + password + "@tcp(mysql:3306)/unaapi?parseTime=true"
        (self.state / "private/v5-migrator-password").write_text(password)
        (self.state / "private/compose.env").write_text("MYSQL_PASSWORD=" + password + "\n")
        raw = (dsn + " password=" + password + " Authorization: Bearer synthetic-token-987\n").encode()
        with self.assertRaises(RuntimeError):
            self.execute(stderr=raw)
        self.assertFalse((self.state / "evidence/v5-migrator-stderr.log").exists())
        bridge.sanitize(self.state)
        uploaded = "\n".join(p.read_text() for p in (self.state / "evidence").iterdir())
        for secret in (password, dsn, "synthetic-token-987"):
            self.assertNotIn(secret, uploaded)
        self.assertIn("REDACTED", uploaded)

    def test_secret_split_at_capture_boundary_is_redacted(self):
        password = "synthetic-password-at-boundary"
        (self.state / "private/v5-migrator-password").write_text(password)
        raw = b"x" * (bridge.LOG_LIMIT - 10) + password.encode()
        with self.assertRaises(RuntimeError):
            self.execute(stderr=raw)
        bridge.sanitize(self.state)
        self.assertNotIn(password[:10], (self.state / "evidence/v5-migrator-stderr.log").read_text())

    def test_complete_secret_with_matching_endpoints_is_fully_redacted(self):
        password = "abcda"
        (self.state / "private/v5-migrator-password").write_text(password)
        with self.assertRaises(RuntimeError):
            self.execute(stderr=password.encode())
        bridge.sanitize(self.state)
        self.assertEqual((self.state / "evidence/v5-migrator-stderr.log").read_text(), "[REDACTED]")

    def test_utf8_secret_split_inside_character_is_redacted(self):
        password = "synthetic-\u5bc6\u7801-secret"
        (self.state / "private/v5-migrator-password").write_text(password, encoding="utf-8")
        raw = b"x" * (bridge.LOG_LIMIT - 11) + password.encode("utf-8")
        with self.assertRaises(RuntimeError):
            self.execute(stderr=raw)
        bridge.sanitize(self.state)
        self.assertNotIn("synthetic-", (self.state / "evidence/v5-migrator-stderr.log").read_text())

    def test_unknown_authorization_headers_and_api_keys_are_redacted(self):
        (self.state / "private/runtime.log").write_text("timestamp Authorization: Basic dXNlcjpwYXNz\nX-API-Key: unknown-credential-123\napi_key=another-key-456\n")
        (self.state / "runtime/fork-results.json").write_text(json.dumps({"Authorization": "Basic dXNlcjpwYXNz", "X-API-Key": "unknown-credential-123"}))
        bridge.sanitize(self.state)
        for name in ("runtime.log", "fork-results.json"):
            data = (self.state / "evidence" / name).read_text()
            for secret in ("dXNlcjpwYXNz", "unknown-credential-123", "another-key-456"):
                self.assertNotIn(secret, data)
        json.loads((self.state / "evidence/fork-results.json").read_text())

    def test_cleanup_pass_requires_observed_absence_and_removes_private_dirs(self):
        (self.state / "private/a.log").write_text("safe diagnostic")
        with patch.object(bridge, "docker", return_value=b"") as docker:
            bridge.finalize(self.state, "synthetic-project", 0, 0)
        self.assertEqual(docker.call_count, 6)
        result = self.read("v5-cleanup.json")
        self.assertEqual(result["status"], "PASS")
        self.assertTrue(all(v["absent"] for v in result["directories"].values()))
        self.assertEqual((self.state / "evidence/a.log").read_text(), "safe diagnostic")

    def test_resource_residual_is_not_cleanup_pass(self):
        with patch.object(bridge, "docker", return_value=b"synthetic-residual\n"), self.assertRaises(RuntimeError):
            bridge.finalize(self.state, "synthetic-project", 0, 0)
        self.assertEqual(self.read("v5-cleanup.json")["status"], "BLOCKED")
        self.assertEqual(self.read("v5-cleanup.json")["resources"]["containers"][0]["status"], "REMAINING")

    def test_cleanup_query_error_is_unknown_not_absent(self):
        with patch.object(bridge, "docker", side_effect=OSError("token=secret")), self.assertRaises(RuntimeError):
            bridge.finalize(self.state, "synthetic-project", 0, 0)
        result = self.read("v5-cleanup.json")
        self.assertEqual(result["resources"]["networks"][0]["status"], "UNKNOWN")
        self.assertNotIn("token=secret", json.dumps(result))

    def test_sanitize_failure_still_cleans_and_is_blocked(self):
        with patch.object(bridge, "sanitize", side_effect=ValueError("secret")), patch.object(bridge, "docker", return_value=b""), self.assertRaises(RuntimeError):
            bridge.finalize(self.state, "synthetic-project", 0, 0)
        self.assertFalse((self.state / "private").exists())
        self.assertEqual(self.read("v5-cleanup.json")["sanitization"], "FAILED")

    def test_directory_delete_failure_is_not_cleanup_pass(self):
        with patch.object(bridge.shutil, "rmtree", side_effect=PermissionError("secret")), patch.object(bridge, "docker", return_value=b""), self.assertRaises(RuntimeError):
            bridge.finalize(self.state, "synthetic-project", 0, 0)
        self.assertFalse(self.read("v5-cleanup.json")["directories"]["private"]["absent"])

    def test_cleanup_command_failure_blocks_even_with_empty_queries(self):
        with patch.object(bridge, "docker", return_value=b""), self.assertRaises(RuntimeError):
            bridge.finalize(self.state, "synthetic-project", 1, 0)
        self.assertEqual(self.read("v5-cleanup.json")["compose_down_exit_code"], 1)

    def test_unneeded_cleanup_is_not_reported_as_executed(self):
        with patch.object(bridge, "docker", return_value=b""):
            bridge.finalize(self.state, "synthetic-project", -1, -1)
        result = self.read("v5-cleanup.json")
        self.assertFalse(result["compose_down_executed"])
        self.assertIsNone(result["compose_down_exit_code"])

    def test_bash_trap_preserves_original_failure_and_always_finalizes(self):
        bash = shutil.which("bash")
        if not bash:
            self.fail("Bash required for the cleanup trap regression")
        script = (bridge.ROOT / "deploy/test-rc0/run.sh").read_text(encoding="utf-8")
        finish = script[script.index("finish() {"):script.index("trap finish EXIT")]
        for has_env, cleanup_rc, original_rc, expected_rc in ((True, 0, 23, 23), (True, 1, 23, 23), (True, 1, 0, 1), (False, 0, 23, 23)):
            with self.subTest(has_env=has_env, cleanup_rc=cleanup_rc, original_rc=original_rc):
                envfile = self.state / "private/compose.env"
                if has_env:
                    envfile.write_text("synthetic=yes\n")
                else:
                    envfile.unlink(missing_ok=True)
                prefix = "set -euo pipefail\nroot=unused\nstate=\"$PWD\"\nproject=synthetic\nTEST_V5=true\nTEST_RC1=true\n"
                # Shell doubles only: this never invokes Python, Docker, or a database.
                doubles = 'compose() { return 0; }\ndocker() { return 0; }\npython3() { if [[ "$2" == finalize ]]; then printf "finalize\\n"; return ' + str(cleanup_rc) + '; fi; return 0; }\n'
                result = subprocess.run([bash, "-c", prefix + doubles + finish + "trap finish EXIT\nexit " + str(original_rc)], cwd=self.state, capture_output=True)
                self.assertEqual(result.returncode, expected_rc, result.stderr.decode(errors="replace"))
                self.assertIn(b"finalize", result.stdout)
                self.assertEqual((self.state / "evidence/result.txt").read_text().strip(), "TEST_RC1_CI_BLOCKED")

    def test_only_evidence_directory_is_uploaded(self):
        workflow = (bridge.ROOT / ".github/workflows/s4-migration-matrix.yml").read_text()
        self.assertIn("path: ${{ runner.temp }}/test-rc0/evidence/", workflow)
        self.assertNotIn("path: ${{ runner.temp }}/test-rc0/\n", workflow)

    def container(self):
        return {"Id": "c" * 64, "Image": "sha256:" + "d" * 64,
                "Config": {"Labels": {"com.docker.compose.project": "synthetic-project-d6"}, "Volumes": {"/var/lib/mysql": {}}},
                "HostConfig": {"Mounts": [], "Binds": [], "VolumesFrom": []},
                "Mounts": [{"Type": "volume", "Name": "a" * 64, "Destination": "/var/lib/mysql"}]}

    def volume(self):
        return {"Name": "a" * 64, "Driver": "local", "Scope": "local", "Labels": None, "Options": None}

    def volume_docker(self, *args):
        if args[:2] == ("volume", "inspect"):
            return json.dumps([self.volume()]).encode()
        if args[:2] == ("image", "inspect"):
            return json.dumps([{"Id": self.container()["Image"], "Config": {"Volumes": {"/var/lib/mysql": {}}}}]).encode()
        if args[:2] == ("ps", "-aq"):
            self.assertIn("--no-trunc", args)
            return (self.container()["Id"] + "\n").encode()
        raise AssertionError("Unexpected synthetic Docker operation")

    def test_anonymous_volume_inventory_is_persisted_before_exact_container_removal(self):
        actual = self.container()
        calls = []
        def docker(*args):
            calls.append(args)
            if args[0] != "rm":
                return self.volume_docker(*args)
            self.assertEqual(args, ("rm", "-v", actual["Id"]))
            self.assertIn("a" * 64, self.read("v5-resource-inventory.json")["volumes"])
            return b""
        with patch.object(bridge, "docker", side_effect=docker):
            bridge.remove_owned_container(self.state, actual, "synthetic-project")
        self.assertEqual(calls[0], ("volume", "inspect", "a" * 64))

    def test_foreign_container_is_never_removed(self):
        actual = self.container()
        actual["Config"]["Labels"]["com.docker.compose.project"] = "another-project"
        with patch.object(bridge, "docker") as docker, self.assertRaises(RuntimeError):
            bridge.remove_owned_container(self.state, actual, "synthetic-project")
        docker.assert_not_called()

    def test_unlabelled_explicit_named_volume_is_not_mistaken_for_anonymous(self):
        actual = self.container()
        actual["HostConfig"]["Binds"] = ["a" * 64 + ":/var/lib/mysql:rw"]
        with patch.object(bridge, "docker", return_value=json.dumps([self.volume()]).encode()) as docker, self.assertRaises(RuntimeError):
            bridge.remove_owned_container(self.state, actual, "synthetic-project")
        self.assertFalse(any(c.args[0] == "rm" for c in docker.call_args_list))

    def test_foreign_labelled_volume_is_not_removed(self):
        volume = self.volume()
        volume["Labels"] = {"com.docker.compose.project": "other-project"}
        with patch.object(bridge, "docker", return_value=json.dumps([volume]).encode()), self.assertRaises(RuntimeError):
            bridge.remove_owned_container(self.state, self.container(), "synthetic-project")

    def test_recorded_volume_queries_prove_absence_or_block_on_residual_or_error(self):
        with patch.object(bridge, "docker", side_effect=self.volume_docker):
            bridge.remember_volumes(self.state, self.container(), "synthetic-project")
        for response, status in ((b"", "PASS"), (("a" * 64 + "\n").encode(), "BLOCKED"), (("a" * 64 + "-other\n").encode(), "PASS")):
            with patch.object(bridge, "docker", return_value=response) as docker:
                self.assertEqual(bridge.recorded_volumes_absent(self.state, "synthetic-project")["status"], status)
            self.assertEqual(docker.call_args.args, ("volume", "ls", "-q"))
        with patch.object(bridge, "docker", side_effect=OSError("secret")):
            result = bridge.recorded_volumes_absent(self.state, "synthetic-project")
        self.assertEqual(result["volumes"]["a" * 64]["status"], "UNKNOWN")

    def test_capture_checks_both_projects_and_marks_collection_failure_partial(self):
        actual = self.container()
        def docker(*args):
            if args[:2] == ("ps", "-aq"):
                if args[-1].startswith("volume="):
                    return (actual["Id"] + "\n").encode()
                return (actual["Id"] + "\n").encode() if args[-1].endswith("-d6") else b""
            if args[0] == "inspect":
                return json.dumps([actual]).encode()
            return self.volume_docker(*args)
        with patch.object(bridge, "docker", side_effect=docker) as calls:
            bridge.capture_resources(self.state, "synthetic-project")
        self.assertIn("a" * 64, self.read("v5-resource-inventory.json")["volumes"])
        self.assertEqual(sum(c.args[0] == "ps" and c.args[-1].startswith("label=") for c in calls.call_args_list), 2)
        with patch.object(bridge, "docker", side_effect=OSError("synthetic-secret")), self.assertRaises(RuntimeError):
            bridge.capture_resources(self.state, "synthetic-project")
        inventory = self.read("v5-resource-inventory.json")
        self.assertEqual(inventory["status"], "PARTIAL")
        self.assertIn("a" * 64, inventory["volumes"])
        self.assertNotIn("synthetic-secret", json.dumps(inventory))

    def test_engine_anonymous_label_and_empty_source_are_verified_together(self):
        # Moby v28 volume/service/service.go marks engine-created anonymous volumes.
        volume = self.volume()
        volume["Labels"] = {"com.docker.volume.anonymous": ""}
        actual = self.container()
        actual["HostConfig"]["Mounts"] = [{"Type": "volume", "Source": "", "Target": "/var/lib/mysql", "VolumeOptions": {"NoCopy": False}}]
        def docker(*args):
            return json.dumps([volume]).encode() if args[:2] == ("volume", "inspect") else self.volume_docker(*args)
        with patch.object(bridge, "docker", side_effect=docker):
            bridge.remember_volumes(self.state, actual, "synthetic-project")
        recorded = self.read("v5-resource-inventory.json")["volumes"][volume["Name"]]
        self.assertEqual(recorded["kind"], "VERIFIED_ANONYMOUS")
        self.assertEqual(recorded["checks"]["creation_source"], "ENGINE_EMPTY_SOURCE")

    def test_project_volume_requires_matching_labels_name_source_and_references(self):
        actual = self.container()
        name = "synthetic-project-d6_mysql-data"
        actual["Mounts"][0]["Name"] = name
        actual["HostConfig"]["Binds"] = [name + ":/var/lib/mysql:rw"]
        volume = {**self.volume(), "Name": name, "Labels": {"com.docker.compose.project": "synthetic-project-d6", "com.docker.compose.volume": "mysql-data"}}
        def docker(*args):
            return json.dumps([volume]).encode() if args[:2] == ("volume", "inspect") else self.volume_docker(*args)
        with patch.object(bridge, "docker", side_effect=docker):
            bridge.remember_volumes(self.state, actual, "synthetic-project")
        self.assertEqual(self.read("v5-resource-inventory.json")["volumes"][name]["kind"], "PROJECT_OWNED")
        actual["HostConfig"]["Binds"] = []
        with patch.object(bridge, "docker", side_effect=docker), self.assertRaisesRegex(RuntimeError, "VOLUME_PROJECT_SOURCE_UNVERIFIED"):
            bridge.remember_volumes(self.state, actual, "synthetic-project")

    def test_target_only_engine_mount_does_not_require_image_volume_declaration(self):
        actual = self.container()
        actual["Config"]["Volumes"] = None
        actual["HostConfig"]["Mounts"] = [{"Type": "volume", "Source": "", "Target": "/var/lib/mysql"}]
        with patch.object(bridge, "docker", side_effect=self.volume_docker) as calls:
            bridge.remember_volumes(self.state, actual, "synthetic-project")
        self.assertFalse(any(c.args[0] == "image" for c in calls.call_args_list))
        self.assertEqual(self.read("v5-resource-inventory.json")["volumes"]["a" * 64]["kind"], "VERIFIED_ANONYMOUS")

    def test_project_volume_second_holder_is_rejected_even_with_same_project_label(self):
        actual = self.container()
        name = "synthetic-project-d6_mysql-data"
        actual["Mounts"][0]["Name"] = name
        actual["HostConfig"]["Binds"] = [name + ":/var/lib/mysql:rw"]
        volume = {**self.volume(), "Name": name, "Labels": {"com.docker.compose.project": "synthetic-project-d6", "com.docker.compose.volume": "mysql-data"}}
        def docker(*args):
            if args[:2] == ("volume", "inspect"):
                return json.dumps([volume]).encode()
            if args[0] == "ps":
                return (actual["Id"] + "\n" + "e" * 64 + "\n").encode()
            if args[0] == "inspect":
                return json.dumps([{**actual, "Id": "e" * 64}]).encode()
            raise AssertionError("Unexpected synthetic Docker operation")
        with patch.object(bridge, "docker", side_effect=docker) as calls, self.assertRaisesRegex(RuntimeError, "VOLUME_EXTERNAL_REFERENCE"):
            bridge.remove_owned_container(self.state, actual, "synthetic-project")
        self.assertFalse(any(c.args[0] in ("rm", "inspect") for c in calls.call_args_list))

    def test_hex_external_volume_with_forged_anonymous_marker_is_not_removed(self):
        actual = self.container()
        actual["HostConfig"]["Mounts"] = [{"Type": "volume", "Source": "a" * 64, "Target": "/var/lib/mysql"}]
        volume = {**self.volume(), "Labels": {"com.docker.volume.anonymous": ""}}
        def docker(*args):
            return json.dumps([volume]).encode() if args[:2] == ("volume", "inspect") else self.volume_docker(*args)
        with patch.object(bridge, "docker", side_effect=docker) as calls, self.assertRaisesRegex(RuntimeError, "VOLUME_EXPLICIT_MOUNT"):
            bridge.remove_owned_container(self.state, actual, "synthetic-project")
        self.assertFalse(any(c.args[0] == "rm" for c in calls.call_args_list))
        rejection = self.read("v5-volume-rejections.json")[-1]
        self.assertEqual(rejection["classification"], "FOREIGN_OR_EXTERNAL")
        self.assertEqual(rejection["volume_name"], "a" * 64)

    def test_stopped_external_reference_blocks_anonymous_volume_removal(self):
        def docker(*args):
            if args[:2] == ("ps", "-aq"):
                return (("c" * 64) + "\n" + ("e" * 64) + "\n").encode()
            if args[0] == "inspect":
                return json.dumps([{**self.container(), "Id": "e" * 64}]).encode()
            return self.volume_docker(*args)
        with patch.object(bridge, "docker", side_effect=docker) as calls, self.assertRaisesRegex(RuntimeError, "VOLUME_EXTERNAL_REFERENCE"):
            bridge.remove_owned_container(self.state, self.container(), "synthetic-project")
        self.assertFalse(any(c.args[0] == "rm" for c in calls.call_args_list))

    def test_missing_mounts_or_invalid_container_id_persists_diagnostics_without_docker(self):
        for key, value, code in (("Mounts", None, "CONTAINER_MOUNTS_UNVERIFIED"), ("Id", "c" * 12, "CONTAINER_ID_UNVERIFIED")):
            with self.subTest(key=key):
                actual = self.container()
                actual[key] = value
                with patch.object(bridge, "docker") as calls, self.assertRaisesRegex(RuntimeError, code):
                    bridge.remove_owned_container(self.state, actual, "synthetic-project")
                calls.assert_not_called()
                self.assertEqual(self.read("v5-volume-rejections.json")[-1]["reason"], code)

    def test_incomplete_mismatched_or_unsupported_volume_inspect_is_diagnosed(self):
        cases = [("Name", "another-volume", "VOLUME_NAME_MISMATCH"), ("Scope", "global", "VOLUME_DRIVER_UNSUPPORTED"),
                 ("Driver", "external-driver", "VOLUME_DRIVER_UNSUPPORTED"), ("Options", {"device": "/secret-path"}, "VOLUME_OPTIONS_UNVERIFIED"),
                 ("Labels", {"com.docker.compose.project": "foreign-secret"}, "VOLUME_FOREIGN_LABEL"),
                 ("Labels", {"secret-key": "secret-value"}, "VOLUME_LABELS_UNVERIFIED")]
        for key, value, code in cases:
            with self.subTest(key=key, code=code):
                volume = {**self.volume(), key: value}
                with patch.object(bridge, "docker", return_value=json.dumps([volume]).encode()), self.assertRaisesRegex(RuntimeError, code):
                    bridge.remember_volumes(self.state, self.container(), "synthetic-project")
                record = self.read("v5-volume-rejections.json")[-1]
                self.assertEqual(record["reason"], code)
                self.assertIn("config_declares_destination", record)
        volume = self.volume()
        del volume["Driver"]
        with patch.object(bridge, "docker", return_value=json.dumps([volume]).encode()), self.assertRaisesRegex(RuntimeError, "VOLUME_INSPECT_INCOMPLETE"):
            bridge.remember_volumes(self.state, self.container(), "synthetic-project")
        self.assertIn("Driver", self.read("v5-volume-rejections.json")[-1]["missing_fields"])
        raw = (self.state / "evidence/v5-volume-rejections.json").read_text()
        for secret in ("another-volume", "external-driver", "/secret-path", "foreign-secret", "secret-key", "secret-value"):
            self.assertNotIn(secret, raw)

    def test_inherited_unknown_destination_and_reference_errors_never_delete(self):
        for change, code in (("inherit", "VOLUME_INHERITED_REFERENCE"), ("destination", "VOLUME_DESTINATION_UNVERIFIED"),
                             ("references", "VOLUME_REFERENCES_UNVERIFIED"), ("image", "VOLUME_IMAGE_DECLARATION_UNVERIFIED")):
            with self.subTest(change=change):
                actual = self.container()
                if change == "inherit":
                    actual["HostConfig"]["VolumesFrom"] = ["foreign-secret"]
                if change == "destination":
                    actual["Config"]["Volumes"] = {}
                def docker(*args):
                    if (change == "references" and args[0] == "ps") or (change == "image" and args[0] == "image"):
                        raise RuntimeError("password=secret-do-not-save")
                    return self.volume_docker(*args)
                with patch.object(bridge, "docker", side_effect=docker) as calls, self.assertRaisesRegex(RuntimeError, code):
                    bridge.remove_owned_container(self.state, actual, "synthetic-project")
                self.assertFalse(any(c.args[0] == "rm" for c in calls.call_args_list))
        raw = (self.state / "evidence/v5-volume-rejections.json").read_text()
        self.assertNotIn("password=secret-do-not-save", raw)
        self.assertNotIn("foreign-secret", raw)

    def test_rejection_write_failure_preserves_reason_and_prohibits_removal(self):
        actual = self.container()
        actual["Mounts"] = None
        with patch.object(bridge, "save", side_effect=OSError("secret")), patch.object(bridge, "docker") as calls, self.assertRaisesRegex(RuntimeError, "CONTAINER_MOUNTS_UNVERIFIED:EVIDENCE_WRITE_FAILED:OSError"):
            bridge.remove_owned_container(self.state, actual, "synthetic-project")
        calls.assert_not_called()

    def test_bad_inspect_shapes_keep_safe_reason_codes(self):
        for data in (b"[]", b"[{},{}]", b"{", b"[null]"):
            with self.subTest(data=data), patch.object(bridge, "docker", return_value=data), self.assertRaisesRegex(RuntimeError, "VOLUME_INSPECT_FAILED"):
                bridge.remember_volumes(self.state, self.container(), "synthetic-project")
        for key in ("Mounts", "Binds", "VolumesFrom"):
            actual = self.container()
            actual["HostConfig"][key] = {}
            with self.subTest(key=key), patch.object(bridge, "docker", side_effect=self.volume_docker), self.assertRaisesRegex(RuntimeError, "VOLUME_HOST_CONFIG_INCOMPLETE"):
                bridge.remember_volumes(self.state, actual, "synthetic-project")
        with patch.object(bridge, "docker", return_value=json.dumps([{**self.volume(), "Labels": []}]).encode()), self.assertRaisesRegex(RuntimeError, "VOLUME_LABELS_UNVERIFIED"):
            bridge.remember_volumes(self.state, self.container(), "synthetic-project")

    def test_earlier_verified_volume_survives_later_rejection(self):
        actual = self.container()
        actual["Mounts"].append({"Type": "volume", "Name": "b" * 64, "Destination": "/synthetic-private-path"})
        def docker(*args):
            if args[:2] == ("volume", "inspect") and args[-1] == "b" * 64:
                return json.dumps([{**self.volume(), "Name": "b" * 64, "Labels": {"com.docker.compose.project": "foreign-secret"}}]).encode()
            return self.volume_docker(*args)
        with patch.object(bridge, "docker", side_effect=docker) as calls, self.assertRaisesRegex(RuntimeError, "VOLUME_FOREIGN_LABEL"):
            bridge.remove_owned_container(self.state, actual, "synthetic-project")
        inventory = self.read("v5-resource-inventory.json")
        self.assertEqual(inventory["status"], "PARTIAL")
        self.assertIn("a" * 64, inventory["volumes"])
        self.assertFalse(any(c.args[0] == "rm" for c in calls.call_args_list))
        with patch.object(bridge, "docker", return_value=b""):
            remaining = bridge.recorded_volumes_absent(self.state, "synthetic-project")
        self.assertEqual(remaining["status"], "UNKNOWN")
        self.assertEqual(remaining["volumes"]["a" * 64]["status"], "ABSENT")
        rejection = (self.state / "evidence/v5-volume-rejections.json").read_text()
        self.assertNotIn("/synthetic-private-path", rejection)
        self.assertNotIn("foreign-secret", rejection)

    def test_rejection_never_emits_raw_inspect_secrets_to_files_or_console(self):
        actual = self.container()
        actual["Config"]["Env"] = ["MYSQL_DSN=user:synthetic-password@tcp(secret-host:3306)/db"]
        actual["HostConfig"]["Binds"] = ["/host/synthetic-secret:/var/lib/mysql:rw"]
        volume = {**self.volume(), "Mountpoint": "/host/secret-mountpoint"}
        stdout, stderr = io.StringIO(), io.StringIO()
        with patch.object(sys, "stdout", stdout), patch.object(sys, "stderr", stderr), patch.object(bridge, "docker", return_value=json.dumps([volume]).encode()), self.assertRaisesRegex(RuntimeError, "VOLUME_EXPLICIT_MOUNT"):
            bridge.remove_owned_container(self.state, actual, "synthetic-project")
        raw = "".join(p.read_text() for p in (self.state / "evidence").glob("*.json")) + stdout.getvalue() + stderr.getvalue()
        for secret in ("synthetic-password", "secret-host", "/host/synthetic-secret", "secret-mountpoint"):
            self.assertNotIn(secret, raw)

    def test_unverified_project_prefixed_name_is_fingerprinted_not_logged(self):
        actual = self.container()
        name = "synthetic-project-d6_synthetic-secret"
        actual["Mounts"][0]["Name"] = name
        volume = {**self.volume(), "Name": name, "Options": {"device": "private"}}
        with patch.object(bridge, "docker", return_value=json.dumps([volume]).encode()), self.assertRaisesRegex(RuntimeError, "VOLUME_OPTIONS_UNVERIFIED"):
            bridge.remember_volumes(self.state, actual, "synthetic-project")
        raw = (self.state / "evidence/v5-volume-rejections.json").read_text()
        self.assertNotIn(name, raw)
        self.assertEqual(self.read("v5-volume-rejections.json")[-1]["volume_fingerprint"], bridge.hashlib.sha256(name.encode()).hexdigest())

    def test_daemon_removal_failure_does_not_clear_inventory_or_allow_cleanup_pass(self):
        def docker(*args):
            if args[0] == "rm":
                raise RuntimeError("v5_child_command_failed")
            return self.volume_docker(*args)
        with patch.object(bridge, "docker", side_effect=docker), self.assertRaisesRegex(RuntimeError, "v5_child_command_failed"):
            bridge.remove_owned_container(self.state, self.container(), "synthetic-project")
        self.assertIn("a" * 64, self.read("v5-resource-inventory.json")["volumes"])
        def remaining(*args):
            return ("a" * 64 + "\n").encode() if args == ("volume", "ls", "-q") else b""
        with patch.object(bridge, "docker", side_effect=remaining), self.assertRaises(RuntimeError):
            bridge.finalize(self.state, "synthetic-project", 0, 1)
        cleanup = self.read("v5-cleanup.json")
        self.assertEqual(cleanup["status"], "BLOCKED")
        self.assertEqual(cleanup["recorded_volumes"]["volumes"]["a" * 64]["status"], "REMAINING")

    def test_migration_outcome_survives_volume_cleanup_rejection(self):
        for code in (0, 1):
            with self.subTest(migrator_exit=code):
                try:
                    self.execute(code=code)
                except RuntimeError:
                    self.assertEqual(code, 1)
                volume = {**self.volume(), "Options": {"device": "secret"}}
                with patch.object(bridge, "docker", return_value=json.dumps([volume]).encode()), self.assertRaisesRegex(RuntimeError, "VOLUME_OPTIONS_UNVERIFIED"):
                    bridge.remove_owned_container(self.state, self.container(), "synthetic-project")
                with patch.object(bridge, "docker", return_value=b""), self.assertRaises(RuntimeError):
                    bridge.finalize(self.state, "synthetic-project", 0, 1)
                self.assertEqual(self.read("v5-cleanup.json")["status"], "BLOCKED")
                self.assertEqual(self.read("v5-outcome.json")["exit_code"], code)

    def test_missing_volume_inventory_cannot_be_cleanup_pass(self):
        (self.state / "evidence/v5-resource-inventory.json").unlink()
        with patch.object(bridge, "docker", return_value=b""), self.assertRaises(RuntimeError):
            bridge.finalize(self.state, "synthetic-project", 0, 0)
        self.assertEqual(self.read("v5-cleanup.json")["recorded_volumes"]["status"], "UNKNOWN")

    def test_private_delete_failure_records_exact_owned_path_and_remains_blocked(self):
        failing = self.state / "private" / "go-work"
        failing.mkdir()
        error = PermissionError(13, "synthetic", str(failing))
        with patch.object(bridge.shutil, "rmtree", side_effect=error):
            result = bridge.delete_sensitive_directory(self.state, "private")
        self.assertFalse(result["absent"])
        self.assertEqual(result["failed_relative_path"], str(Path("private/go-work")))
        self.assertIn("uid", result["target"])
        self.assertTrue(bridge.delete_sensitive_directory(self.state, "private")["absent"])

    def test_corrupt_inventory_still_deletes_sensitive_directories_and_blocks(self):
        for value in ("{", "[]", '{"project":"synthetic-project","status":"COMPLETE","volumes":null}'):
            with self.subTest(value=value):
                (self.state / "private").mkdir(exist_ok=True)
                (self.state / "runtime").mkdir(exist_ok=True)
                (self.state / "evidence/v5-resource-inventory.json").write_text(value)
                with patch.object(bridge, "docker", return_value=b""), self.assertRaises(RuntimeError):
                    bridge.finalize(self.state, "synthetic-project", 0, 0)
                self.assertEqual(self.read("v5-cleanup.json")["recorded_volumes"]["status"], "UNKNOWN")
                self.assertFalse((self.state / "private").exists())
                self.assertFalse((self.state / "runtime").exists())

    def test_rendered_go_container_uses_runner_uid_and_owned_build_cache(self):
        env = {"GITHUB_ACTIONS": "true", "TEST_RC1": "true", "TEST_V5": "true", "RUNNER_TEMP": self.directory.name}
        env.update({k: "synthetic-image" for k in ("MYSQL_IMAGE", "REDIS_IMAGE", "NODE_IMAGE", "BUSINESS_IMAGE", "NEWAPI_IMAGE", "RUNNER_IMAGE", "GO_ACCEPTANCE_IMAGE")})
        with patch.dict(os.environ, env), patch.object(sys, "platform", "linux"), patch.object(os, "getuid", return_value=1001, create=True), patch.object(os, "getgid", return_value=1001, create=True):
            runpy.run_path(str(bridge.ROOT / "deploy/test-rc0/prepare.py"), run_name="__test_prepare__")
        service = json.loads((self.state / "override.json").read_text())["services"]["go-acceptance"]
        self.assertEqual(service["user"], "1001:1001")
        self.assertEqual(service["working_dir"], "/work")
        self.assertEqual(service["environment"]["GOCACHE"], "/work/.gocache")

    def test_payment_selection_restores_four_order_fixture_with_unchanged_query(self):
        source = (bridge.ROOT / "services/business-api/internal/isolation/task_d_test.go").read_text(encoding="utf-8")
        script = (bridge.ROOT / "deploy/test-rc1/go-acceptance.sh").read_text()
        selector = re.search(r"-run '(\^TestTaskDIsolated[^']+)'", script).group(1).split("/")[1]
        selected = [name for name in re.findall(r't.Run\("([^"]+)"', source) if re.search(selector, name)]
        self.assertEqual(selected, ["linux_process_kill_recovery", "G_H_I_J_payment"])
        recovery = source.split('t.Run("linux_process_kill_recovery"', 1)[1].split('t.Run("G_H_I_J_payment"', 1)[0]
        payment = source.split('t.Run("G_H_I_J_payment"', 1)[1].split('t.Run("temporary_redis_projection"', 1)[0]
        self.assertIn('[]string{"paid", "credited"}', recovery)
        self.assertEqual(payment.count("svc.CreateOrder("), 2)
        query = re.search(r'count\("(SELECT COUNT\(\*\) FROM payment_orders p JOIN[^"\n]+)"\) != 4', source).group(1)
        db = sqlite3.connect(":memory:")
        self.addCleanup(db.close)
        db.create_function("CONCAT", -1, lambda *args: "".join(args))
        db.executescript("CREATE TABLE payment_orders(id TEXT,order_no TEXT,status TEXT,amount INTEGER); CREATE TABLE payment_order_funds(order_id TEXT,credited_amount NUMERIC); CREATE TABLE transactions(transaction_no TEXT,type TEXT,funding_source TEXT,related_order_id TEXT,amount NUMERIC);")
        for i in range(4):
            db.execute("INSERT INTO payment_orders VALUES(?,?,?,100)", (str(i), str(i), "credited"))
            db.execute("INSERT INTO payment_order_funds VALUES(?,1)", (str(i),))
            db.execute("INSERT INTO transactions VALUES(?,'recharge','payment',?,1)", ("payment:" + str(i), str(i)))
            if i == 1:
                self.assertEqual(db.execute(query).fetchone()[0], 2)
        self.assertEqual(db.execute(query).fetchone()[0], 4)
        db.execute("UPDATE payment_order_funds SET credited_amount=2 WHERE order_id='0'")
        self.assertEqual(db.execute(query).fetchone()[0], 3)

    def test_payment_success_parser_requires_both_child_success_lines(self):
        script = (bridge.ROOT / "deploy/test-rc1/run-contracts.sh").read_text()
        program = script.split("<<'PY'\n", 1)[1].split("\nPY", 1)[0]
        r4 = re.findall(r'^func (TestCMR4\w+)\(', (bridge.ROOT / 'services/business-api/internal/er6/cm_r4_test.go').read_text(encoding='utf-8'), re.M)
        initial = re.findall(r'^func (TestInitial\w+)\(', (bridge.ROOT / 'services/business-api/internal/er6/erinit_test.go').read_text(encoding='utf-8'), re.M)
        log = self.state / "private/coverage.log"
        output = self.state / "evidence/coverage.json"
        lines = ["--- PASS: " + name + " (0s)" for name in r4 + initial]
        lines.append("    --- PASS: TestTaskDIsolated/G_H_I_J_payment (0s)")
        with patch.object(sys, "argv", ["-", str(log), str(output)]), patch.dict(os.environ, TEST_V5="true"):
            log.write_text("\n".join(lines))
            with self.assertRaises(AssertionError):
                exec(compile(program, "coverage-parser", "exec"), {})
            log.write_text("\n".join(lines + ["    --- PASS: TestTaskDIsolated/linux_process_kill_recovery (0s)"]))
            exec(compile(program, "coverage-parser", "exec"), {})


if __name__ == "__main__":
    if sys.platform != "linux":
        raise SystemExit("Linux verification required")
    unittest.main(verbosity=2)
