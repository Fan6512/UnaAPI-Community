"""S5.9 发行接线离线反例；不连接 Docker 或数据库。"""
import copy
import importlib.util
import json
from pathlib import Path
import unittest

spec = importlib.util.spec_from_file_location("release_check", Path(__file__).with_name("check-s59-compose.py"))
checker = importlib.util.module_from_spec(spec)
spec.loader.exec_module(checker)


class ReleaseWiringTests(unittest.TestCase):
    def setUp(self):
        self.config = json.loads(checker.OVERRIDE.read_text(encoding="utf-8"))

    def test_fixed_ids_and_exact_cutover_scope(self):
        services = self.config["services"]
        self.assertEqual(set(services), {"business-api", "worker", "admin", "newapi"})
        self.assertEqual(services["business-api"]["image"], "sha256:bd4ae65bebc6cdcbadc3eab5e4b2f886d3b0e6b332a8b388ad6b0bac0925a301")
        self.assertEqual(services["admin"]["image"], "sha256:90fd391351799b19d8b005b21fcbd2512f09176d63c22fc959ecef09ee3728fd")
        self.assertEqual(services["newapi"]["image"], "sha256:73321dd189c5faa8cb991890b8c055235e4fc530475bc8c4d1547c580cd66708")
        self.assertEqual(checker.validate(self.config)["runtime"], "NOT_RUN")

    def test_inherited_entrypoint_command_build_and_image_are_rejected(self):
        for field, value in (("image", "latest"), ("entrypoint", ["/old-server"]), ("command", ["bootstrap"]), ("build", "."), ("pull_policy", "always"), ("platform", "linux/arm64")):
            with self.subTest(field=field):
                config = copy.deepcopy(self.config)
                config["services"]["business-api"][field] = value
                with self.assertRaises(ValueError):
                    checker.validate(config)

    def test_adoption_setting_is_api_only(self):
        self.config["services"]["worker"]["environment"] = {"CHANNEL_ADOPTION_NEWAPI_SCHEMA": "new_api"}
        with self.assertRaisesRegex(ValueError, "ADOPTION_ENV_SCOPE"):
            checker.validate(self.config)

    def test_admin_must_target_business_service(self):
        self.config["services"]["admin"]["environment"]["BUSINESS_API_URL"] = "https://external.invalid"
        with self.assertRaisesRegex(ValueError, "ENVIRONMENT_CONTRACT_MISMATCH"):
            checker.validate(self.config)

    def test_old_program_or_admin_asset_mounts_cannot_shadow_image(self):
        for name, target in (("business-api", "/usr/local/bin"), ("worker", "/usr"), ("admin", "/app/apps/admin/.next/static"), ("newapi", "/new-api")):
            with self.subTest(name=name):
                config = copy.deepcopy(self.config)
                config["services"][name]["volumes"] = [{"type": "bind", "source": "/private/do-not-print", "target": target}]
                with self.assertRaisesRegex(ValueError, "IMAGE_CONTENT_SHADOWED") as error:
                    checker.validate(config)
                self.assertNotIn("do-not-print", str(error.exception))

    def test_secret_and_persistent_data_mounts_are_preserved(self):
        self.config["services"]["business-api"]["volumes"] = [{"target": "/run/secrets/keyring.json", "source": "/private/synthetic-password"}]
        self.config["services"]["newapi"]["volumes"] = [{"target": "/data", "source": "existing-volume"}]
        self.config["services"]["business-api"]["environment"]["MYSQL_DSN"] = "synthetic-password@tcp(mysql)/synthetic"
        result = checker.validate(self.config)
        self.assertNotIn("synthetic-password", json.dumps(result))
        self.assertEqual(result["status"], "STATIC_CONFIG_PASS")

    def test_unresolved_mount_is_rejected(self):
        self.config["services"]["newapi"]["volumes"] = ["/private/path:/new-api"]
        with self.assertRaisesRegex(ValueError, "VOLUME_NOT_RESOLVED"):
            checker.validate(self.config)

    def test_config_secret_or_tmpfs_cannot_shadow_program(self):
        for kind, value in (("configs", [{"source": "old", "target": "/new-api"}]), ("secrets", [{"source": "old", "target": "/new-api"}]), ("tmpfs", ["/new-api:mode=0755"])):
            with self.subTest(kind=kind):
                config = copy.deepcopy(self.config)
                config["services"]["newapi"][kind] = value
                with self.assertRaisesRegex(ValueError, "IMAGE_CONTENT_SHADOWED"):
                    checker.validate(config)

    def test_billing_is_not_implicitly_selected(self):
        self.assertNotIn("billing-ingest", checker.validate(self.config)["services"])
        with self.assertRaisesRegex(ValueError, "SERVICE_MISSING:billing-ingest"):
            checker.validate(self.config, billing=True)

    def test_explicit_billing_config_still_uses_frozen_business_image(self):
        for name, entrypoint in checker.BILLING.items():
            self.config["services"][name] = dict(self.config["services"]["worker"], entrypoint=[entrypoint])
        self.assertEqual(len(checker.validate(self.config, billing=True)["services"]), 7)
        self.config["services"]["billing-settlement"]["image"] = "old"
        with self.assertRaisesRegex(ValueError, "SERVICE_CONTRACT_MISMATCH"):
            checker.validate(self.config, billing=True)


if __name__ == "__main__":
    unittest.main()
