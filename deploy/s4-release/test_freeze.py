import importlib.util
import hashlib
import json
import pathlib
import tempfile
import unittest
from unittest.mock import patch


ROOT = pathlib.Path(__file__).resolve().parent


class ReleaseContract(unittest.TestCase):
    def test_package_uses_exact_git_bytes_and_only35(self):
        spec = importlib.util.spec_from_file_location("freeze", ROOT / "freeze.py")
        freeze = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(freeze)
        binary_content = b"\x7fELF\x02\x01" + b"\x00" * 12 + b"\x3e\x00" + b"test-only-binary"
        with tempfile.TemporaryDirectory() as directory:
            root = pathlib.Path(directory)
            binary = root / "test-binary"
            binary.write_bytes(binary_content)
            output = root / "package"
            with patch.object(freeze, "BINARY_SHA256", hashlib.sha256(binary_content).hexdigest()):
                receipt = freeze.freeze(binary, output, freeze.RUNTIME_IMAGE)
            self.assertEqual((output / "migrator").read_bytes(), binary_content)
            self.assertEqual(json.loads((output / "package.json").read_text()), receipt)
            self.assertEqual(len(receipt["migration_manifest"]), 37)
            self.assertEqual({p.name for p in (output / "migrations").iterdir()}, set(receipt["migration_manifest"]))
            for name, digest in receipt["migration_manifest"].items():
                actual = (output / "migrations" / name).read_bytes()
                self.assertEqual(actual, freeze.git("show", f"{freeze.SOURCE}:{freeze.MIGRATIONS}/{name}"))
                self.assertEqual(hashlib.sha256(actual).hexdigest(), digest)
            self.assertEqual([p.name for p in (output / "only35").iterdir()], [freeze.SQL35])
            self.assertEqual((output / "only35" / freeze.SQL35).read_bytes(), (output / "migrations" / freeze.SQL35).read_bytes())
            self.assertEqual(receipt["production_release"], "BLOCKED")

    def test_write_failure_does_not_publish_complete_receipt(self):
        spec = importlib.util.spec_from_file_location("freeze", ROOT / "freeze.py")
        freeze = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(freeze)
        binary_content = b"\x7fELF\x02\x01" + b"\x00" * 12 + b"\x3e\x00" + b"test-only-binary"
        original_write = pathlib.Path.write_bytes

        def fail_sql_write(path, content):
            if path.suffix == ".sql":
                raise OSError("simulated disk failure")
            return original_write(path, content)

        with tempfile.TemporaryDirectory() as directory:
            root = pathlib.Path(directory)
            binary = root / "test-binary"
            binary.write_bytes(binary_content)
            output = root / "package"
            with patch.object(freeze, "BINARY_SHA256", hashlib.sha256(binary_content).hexdigest()), patch.object(pathlib.Path, "write_bytes", fail_sql_write):
                with self.assertRaisesRegex(OSError, "simulated disk failure"):
                    freeze.freeze(binary, output, freeze.RUNTIME_IMAGE)
            self.assertTrue((output / "migrator").exists())
            self.assertFalse((output / "package.json").exists())

    def test_standalone_migrator_has_no_implicit_business_pairing(self):
        compose = (ROOT / "compose.migrator.yml").read_text()
        for required in ("s4-migrator:", "image: mysql:8.4.10@sha256:870634c634aae968ea1a93e5c094a14e00c692da2ee9bed956b3dfcc7bd08cb0", "${MIGRATOR_MYSQL_DSN:?",
                         "${MIGRATOR_PACKAGE_DIR:?", "${MIGRATOR_NETWORK:?",
                         'entrypoint: ["/release/migrator"]', 'command: ["-dir", "/release/only35"]',
                         "read_only: true", "external: true", "create_host_path: false"):
            self.assertIn(required, compose)
        for forbidden in ("BUSINESS_IMAGE", "BUSINESS_MYSQL_DSN", "${MIGRATOR_IMAGE", "/app/migrations", "build:"):
            self.assertNotIn(forbidden, compose)

    def test_rejects_unmeasured_binary_and_preserves_existing_output(self):
        spec = importlib.util.spec_from_file_location("freeze", ROOT / "freeze.py")
        freeze = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(freeze)
        with tempfile.TemporaryDirectory() as directory:
            root = pathlib.Path(directory)
            binary = root / "unapproved"
            binary.write_bytes(b"old migrator")
            output = root / "package"
            with self.assertRaisesRegex(ValueError, "binary_sha256"):
                freeze.freeze(binary, output, freeze.RUNTIME_IMAGE)
            self.assertFalse(output.exists())
            output.mkdir()
            with self.assertRaises(FileExistsError):
                freeze.freeze(binary, output, freeze.RUNTIME_IMAGE)

    def test_rejects_mutable_runtime_image(self):
        spec = importlib.util.spec_from_file_location("freeze", ROOT / "freeze.py")
        freeze = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(freeze)
        with tempfile.TemporaryDirectory() as directory:
            with self.assertRaisesRegex(ValueError, "runtime_image_digest"):
                freeze.freeze(pathlib.Path(directory) / "binary", pathlib.Path(directory) / "out", "runtime:latest")


if __name__ == "__main__":
    unittest.main()
