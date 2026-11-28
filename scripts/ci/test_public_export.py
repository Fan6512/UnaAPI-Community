import importlib.util
import unittest
from pathlib import Path

SCRIPT = Path(__file__).with_name("check-public-export.py")
SPEC = importlib.util.spec_from_file_location("check_public_export", SCRIPT)
CHECK = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(CHECK)


class PublicExportPolicyTests(unittest.TestCase):
    def test_allowlist_ignores_comments_and_blank_lines(self):
        paths, errors = CHECK.parse_allowlist("# approved\n\nREADME.md\n")
        self.assertEqual(paths, {"README.md"})
        self.assertEqual(errors, [])

    def test_duplicate_allowlist_entry_fails(self):
        _, errors = CHECK.parse_allowlist("README.md\nREADME.md\n")
        self.assertEqual(len(errors), 1)

    def test_exact_inventory_rejects_unlisted_and_stale_paths(self):
        errors = CHECK.compare_inventory(
            {"README.md", "LICENSE"},
            {"README.md", "new-file.txt"},
        )
        self.assertIn("unlisted tracked path: new-file.txt", errors)
        self.assertIn("stale allowlist path: LICENSE", errors)

    def test_env_example_is_allowed(self):
        self.assertEqual(CHECK.validate_path("services/api/.env.example"), [])

    def test_real_env_file_is_rejected(self):
        self.assertTrue(CHECK.validate_path("services/api/.env.production"))

    def test_private_workspace_component_is_rejected(self):
        self.assertTrue(CHECK.validate_path("private-data/evidence/report.md"))

    def test_path_traversal_is_rejected(self):
        self.assertTrue(CHECK.validate_path("../outside.txt"))
        self.assertTrue(CHECK.validate_path("docs/../outside.txt"))

    def test_noncanonical_paths_and_named_env_files_are_rejected(self):
        for path in ("docs//a.md", "docs/./a.md", "C:/example.txt", "README.md ", "deploy/config.env", "deploy/config.env.local", ".git/config"):
            with self.subTest(path=path):
                self.assertTrue(CHECK.validate_path(path))
        self.assertEqual(CHECK.validate_path("deploy/config.env.example"), [])

    def test_nonregular_index_entries_are_rejected(self):
        for mode in (b"120000", b"160000"):
            entry = mode + b" " + b"0" * 40 + b" 0\tfile\0"
            self.assertTrue(CHECK.validate_index_entries(entry))
        self.assertEqual(CHECK.validate_index_entries(b"100644 " + b"0" * 40 + b" 0\tfile\0"), [])

    def test_secret_and_backup_file_types_are_rejected(self):
        for path in ("certs/server.pem", "deploy/id_rsa", "logs/app.log", "db/backup.dump"):
            with self.subTest(path=path):
                self.assertTrue(CHECK.validate_path(path))

    def test_runtime_evidence_placeholder_is_the_only_evidence_exception(self):
        self.assertEqual(CHECK.validate_path("runtime/evidence/README.md"), [])
        self.assertTrue(CHECK.validate_path("runtime/evidence/run-001.json"))


if __name__ == "__main__":
    unittest.main()
