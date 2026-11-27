"""Local artifact integration checks; no runtime, network or paid requests."""
import importlib.util
import json
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[3]

class ForkIntegrationTest(unittest.TestCase):
    @classmethod
    def parse_args(cls):
        import argparse
        parser = argparse.ArgumentParser()
        parser.add_argument('--source', type=Path, required=True)
        parser.add_argument('--pwsh', default='pwsh')
        cls.args, remaining = parser.parse_known_args()
        import sys
        sys.argv = [sys.argv[0], *remaining]

    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(prefix='una-u2-artifact-')
        self.addCleanup(self.temp.cleanup)
        self.repo = Path(self.temp.name)
        self.integration = self.repo / 'integrations/new-api'
        shutil.copytree(ROOT / 'integrations/new-api', self.integration)
        self.manifest = json.loads((self.integration / 'manifest.json').read_text(encoding='utf-8-sig'))
        self.sbom = self.repo / 'fixture.cdx.json'
        self.sbom.write_text(json.dumps({'bomFormat': 'CycloneDX', 'specVersion': '1.6', 'components': [{'name': 'integration-test-fixture'}]}))
        spec = importlib.util.spec_from_file_location('release_check', self.integration / 'release/release.py')
        self.release = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(self.release)

    def materialize(self, expected_error=None, source=None):
        result = subprocess.run([self.args.pwsh, '-NoProfile', '-File', str(self.integration / 'scripts/materialize.ps1'), '-Source', str(source or self.args.source), '-Destination', str(self.repo / 'fork')], capture_output=True, text=True, encoding='utf-8')
        if expected_error:
            self.assertNotEqual(result.returncode, 0)
            self.assertIn(expected_error, result.stderr)
        else:
            self.assertEqual(result.returncode, 0, result.stderr)
            return json.loads(result.stdout)

    def test_materialize_fixed_commit_tree(self):
        upstream = self.repo / 'upstream.git'
        subprocess.run(['git', 'init', '--bare', str(upstream)], check=True, capture_output=True)
        subprocess.run(['git', '-C', str(upstream), 'fetch', '--depth=1', str(self.args.source), self.manifest['upstream']['commit']], check=True, capture_output=True)
        subprocess.run(['git', '-C', str(upstream), 'update-ref', 'refs/heads/fixed-upstream', 'FETCH_HEAD'], check=True, capture_output=True)
        subprocess.run(['git', '-C', str(upstream), 'symbolic-ref', 'HEAD', 'refs/heads/fixed-upstream'], check=True, capture_output=True)
        absent = subprocess.run(['git', '-C', str(upstream), 'cat-file', '-e', self.manifest['fork']['commit']], capture_output=True)
        self.assertNotEqual(absent.returncode, 0)
        result = self.materialize(source=upstream)
        self.assertEqual(result['Head'], self.manifest['fork']['commit'])
        self.assertEqual(result['Tree'], self.manifest['fork']['tree'])
        self.assertEqual(result['ArtifactCount'], 1)
        self.release.verify(self.repo, self.repo / 'fork', self.sbom)
        self.materialize('Destination already exists')

    def test_hash_tamper_rejected_before_clone(self):
        bundle = self.integration / 'artifacts/fork-candidate.bundle'
        bundle.write_bytes(bundle.read_bytes() + b'tampered')
        self.materialize('artifact hash mismatch')
        self.assertFalse((self.repo / 'fork').exists())
        with self.assertRaisesRegex(ValueError, 'artifact hash mismatch'):
            self.release.verify(self.repo, self.args.source, self.sbom)

    def test_unlisted_artifact_rejected_before_clone(self):
        (self.integration / 'artifacts/unlisted.patch').write_text('unexpected')
        self.materialize('artifact directory does not exactly match')
        self.assertFalse((self.repo / 'fork').exists())
        with self.assertRaisesRegex(ValueError, 'artifact directory does not exactly match'):
            self.release.verify(self.repo, self.args.source, self.sbom)

    def test_wrong_tree_rejected(self):
        self.manifest['fork']['tree'] = '0' * 40
        (self.integration / 'manifest.json').write_text(json.dumps(self.manifest))
        self.materialize('materialized identity mismatch')
        with self.assertRaisesRegex(ValueError, 'fork tree mismatch'):
            self.release.verify(self.repo, self.args.source, self.sbom)

    def test_release_manifest_and_licenses(self):
        record = self.release.verify(self.repo, self.args.source, self.sbom)
        self.assertEqual(record['fork_commit'], self.manifest['fork']['commit'])
        self.assertEqual(record['result_tree'], self.manifest['fork']['tree'])
        self.assertGreater(record['modification_count'], 0)
        (self.integration / 'release/licenses/NOTICE').write_text('tampered')
        with self.assertRaisesRegex(ValueError, 'retained license differs'):
            self.release.verify(self.repo, self.args.source, self.sbom)

    def test_release_wrong_commit_rejected(self):
        self.manifest['fork']['commit'] = '0' * 40
        (self.integration / 'manifest.json').write_text(json.dumps(self.manifest))
        with self.assertRaisesRegex(ValueError, 'fork commit mismatch'):
            self.release.verify(self.repo, self.args.source, self.sbom)

    def test_release_modification_inventory_rejected(self):
        path = self.integration / 'release/una-modifications.json'
        modifications = json.loads(path.read_text())
        modifications['files'] = []
        path.write_text(json.dumps(modifications))
        with self.assertRaisesRegex(ValueError, 'modification file list differs'):
            self.release.verify(self.repo, self.args.source, self.sbom)

    def test_release_sbom_required(self):
        self.sbom.write_text('{}')
        with self.assertRaisesRegex(ValueError, 'SBOM must be CycloneDX'):
            self.release.verify(self.repo, self.args.source, self.sbom)

if __name__ == '__main__':
    # Parse before unittest consumes custom arguments.
    ForkIntegrationTest.parse_args()
    unittest.main(verbosity=2)
