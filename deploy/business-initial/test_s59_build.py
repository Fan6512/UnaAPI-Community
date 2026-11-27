"""构建准备的离线边界测试；不启动 Docker，不连接任何数据库。"""
import importlib.util
import io
import json
import pathlib
import tarfile
import tempfile
import unittest
import subprocess
from types import SimpleNamespace
from unittest.mock import patch


def load(name):
    path = pathlib.Path(__file__).with_name(name + ".py")
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


prepare = load("prepare-s59-build")
builder = load("build-s59-candidate")


class BuildPreparationTests(unittest.TestCase):
    def test_p09_exports_only_fixed_business_console_inputs(self):
        with tempfile.TemporaryDirectory() as tmp:
            out = pathlib.Path(tmp) / "p09"
            inputs = prepare.prepare_p09(out)
            self.assertEqual(inputs["source_commit"], prepare.P09_BASE)
            self.assertEqual(inputs["goproxy"], "https://goproxy.cn")
            self.assertIsNone(inputs["fork_tree"])
            self.assertEqual([i["name"] for i in inputs["images"]], ["business", "console"])
            for image in inputs["images"]:
                name = image["name"]
                self.assertEqual(builder.digest(out / (name + ".tar")), image["context_sha256"])
                self.assertEqual(builder.digest(out / (name + ".Dockerfile")), image["dockerfile_sha256"])
            with tarfile.open(out / "console.tar") as archive:
                names = archive.getnames()
            self.assertIn("apps/console/components/recharge-form.tsx", names)
            self.assertIn("apps/console/components/wallet-usage.tsx", names)
            self.assertFalse(any(n.startswith("apps/admin/") or n.startswith(".ai/") or n.endswith("/.env") for n in names))
            self.assertEqual(inputs["runner_sha256"], builder.digest(out / "build-s59-candidate.py"))

    def test_p09_drift_and_existing_output_are_rejected(self):
        with tempfile.TemporaryDirectory() as tmp, patch.object(prepare, "git", return_value=b"wrong"):
            out = pathlib.Path(tmp) / "new"
            with self.assertRaises(ValueError):
                prepare.prepare_p09(out)
            self.assertFalse(out.exists())
            with self.assertRaises(ValueError):
                prepare.prepare_p09(pathlib.Path(tmp))

    def test_unknown_dependency_proxy_is_rejected_before_docker(self):
        with tempfile.TemporaryDirectory() as tmp, patch.object(builder, "preflight"), patch.object(builder.subprocess, "run") as docker:
            folder = pathlib.Path(tmp)
            (folder / "build-inputs.json").write_text(json.dumps({"goproxy": "http://untrusted.example"}))
            with self.assertRaises(ValueError):
                builder.build(folder, "approved")
            docker.assert_not_called()

    def test_console_builder_uses_node_base_and_exports_verified_standalone(self):
        with tempfile.TemporaryDirectory() as tmp, patch.object(builder, "preflight"):
            folder = pathlib.Path(tmp)
            (folder / "build-s59-candidate.py").write_bytes(b"runner")
            with tarfile.open(folder / "console.tar", "w"):
                pass
            (folder / "console.Dockerfile").write_bytes(b"fixed-console-recipe")
            node = "node@sha256:" + "e" * 64
            inputs = {"runner_sha256": builder.digest(folder / "build-s59-candidate.py"), "source_commit": prepare.P09_BASE, "fork_tree": None, "bases": {"node_image": node}, "images": [{"name": "console", "context_sha256": builder.digest(folder / "console.tar"), "dockerfile_sha256": builder.digest(folder / "console.Dockerfile")}]}
            (folder / "build-inputs.json").write_text(json.dumps(inputs))
            image = {"Id": "sha256:" + "a" * 64, "Os": "linux", "Architecture": "amd64", "Config": {"Cmd": ["sh", "-ec", "exec node apps/console/server.js"]}}
            def command(args, **kwargs):
                if args[1] == "cp":
                    pathlib.Path(args[-1]).write_bytes(b"synthetic-standalone")
                return SimpleNamespace(returncode=0)
            class SavedImage:
                stdout = io.BytesIO(b"synthetic-image-archive")
                def __enter__(self): return self
                def __exit__(self, *args): pass
                def wait(self): return 0
            with patch.object(builder, "run", side_effect=[json.dumps([image]), json.dumps([image]), "b" * 64, ""]), patch.object(builder.subprocess, "run", side_effect=command) as docker, patch.object(builder.subprocess, "Popen", return_value=SavedImage()):
                builder.build(folder, "approved", "console")
            builds = [c.args[0] for c in docker.call_args_list if c.args[0][1] == "build"]
            self.assertEqual(len(builds), 1)
            self.assertIn("NODE_IMAGE=" + node, builds[0])
            self.assertFalse(any("GO_IMAGE=" in a for a in builds[0]))
            receipt = json.loads((folder / "artifacts/build-result.json").read_text())
            record = receipt["images"][0]
            self.assertEqual(record["component"], "console")
            self.assertEqual(record["container_cleanup"], "PASS")
            self.assertEqual(record["binary_sha256"]["/app/apps/console/server.js"], prepare.sha(b"synthetic-standalone"))
            self.assertEqual(record["archive_sha256"], builder.digest(folder / "artifacts/console-image.tar.gz"))
            self.assertEqual(receipt["runtime_contract_tests"], "NOT_RUN")

    def test_existing_output_is_preserved(self):
        with tempfile.TemporaryDirectory() as tmp:
            folder = pathlib.Path(tmp)
            sentinel = folder / "user-file"
            sentinel.write_text("keep")
            with self.assertRaises(ValueError), patch.object(prepare, "git") as git:
                prepare.prepare(folder, folder)
            git.assert_not_called()
            self.assertEqual(sentinel.read_text(), "keep")

    def test_candidate_drift_prevents_archive(self):
        with tempfile.TemporaryDirectory() as tmp, patch.object(prepare, "git", return_value=b"wrong"):
            out = pathlib.Path(tmp) / "new"
            with self.assertRaises(ValueError):
                prepare.prepare(out, pathlib.Path(tmp))
            self.assertFalse(out.exists())

    def test_fork_drift_prevents_archive(self):
        with tempfile.TemporaryDirectory() as tmp, patch.object(prepare, "git", side_effect=[prepare.BASE_TREE.encode(), b"wrong"]):
            out = pathlib.Path(tmp) / "new"
            with self.assertRaises(ValueError):
                prepare.prepare(out, pathlib.Path(tmp))
            self.assertFalse(out.exists())

    def test_wrong_platform_runs_no_docker(self):
        with patch.object(builder.platform, "system", return_value="Windows"), patch.object(builder, "run") as run:
            with self.assertRaises(ValueError):
                builder.preflight("approved")
            run.assert_not_called()

    def test_wrong_host_runs_no_docker(self):
        with patch.object(builder.platform, "system", return_value="Linux"), patch.object(builder.platform, "machine", return_value="x86_64"), patch.object(builder.platform, "node", return_value="unexpected"), patch.object(builder, "run") as run:
            with self.assertRaises(ValueError):
                builder.preflight("approved")
            run.assert_not_called()

    def test_production_marker_rejected(self):
        with patch.object(builder.platform, "system", return_value="Linux"), patch.object(builder.platform, "machine", return_value="x86_64"), patch.object(builder.platform, "node", return_value="approved"), patch.object(builder.os.path, "lexists", return_value=True), patch.object(builder, "run") as run:
            with self.assertRaises(ValueError):
                builder.preflight("approved")
            run.assert_not_called()

    def test_dangling_production_link_rejected_before_docker(self):
        with patch.object(builder.platform, "system", return_value="Linux"), patch.object(builder.platform, "machine", return_value="x86_64"), patch.object(builder.platform, "node", return_value="approved"), patch.object(builder.pathlib.Path, "exists", return_value=False), patch.object(builder.os.path, "lexists", return_value=True) as marker, patch.object(builder, "run") as run:
            with self.assertRaises(ValueError):
                builder.preflight("approved")
            marker.assert_called_once_with("/opt/unaapi-business")
            run.assert_not_called()

    def test_tampered_archive_prevents_build(self):
        with tempfile.TemporaryDirectory() as tmp, patch.object(builder, "preflight"), patch.object(builder.subprocess, "run") as docker:
            folder = pathlib.Path(tmp)
            runner = folder / "build-s59-candidate.py"
            runner.write_bytes(b"fixed-runner")
            (folder / "business.tar").write_bytes(b"tampered")
            inputs = {"runner_sha256": builder.digest(runner), "images": [{"name": "business", "context_sha256": "incorrect"}]}
            (folder / "build-inputs.json").write_text(json.dumps(inputs))
            with self.assertRaises(ValueError):
                builder.build(folder, "approved")
            docker.assert_not_called()
            self.assertFalse((folder / "artifacts").exists())

    def test_archive_path_escape_rejected(self):
        content = io.BytesIO()
        with tarfile.open(fileobj=content, mode="w") as archive:
            info = tarfile.TarInfo("../outside")
            archive.addfile(info)
        content.seek(0)
        with tempfile.TemporaryDirectory() as tmp, tarfile.open(fileobj=content) as archive:
            with self.assertRaises(tarfile.FilterError):
                archive.extractall(tmp, filter="data")

    def test_extraction_error_survives_cleanup_failure(self):
        with tempfile.TemporaryDirectory() as tmp, patch.object(builder, "preflight"):
            folder = pathlib.Path(tmp)
            runner = folder / "build-s59-candidate.py"
            runner.write_bytes(b"runner")
            with tarfile.open(folder / "business.tar", "w"):
                pass
            (folder / "business.Dockerfile").write_bytes(b"fixed")
            inputs = {"runner_sha256": builder.digest(runner), "source_commit": prepare.BASE, "fork_tree": prepare.FORK_TREE, "bases": {"go_image": "go@sha256:" + "c" * 64, "runtime_image": "runtime@sha256:" + "d" * 64}, "images": [{"name": "business", "context_sha256": builder.digest(folder / "business.tar"), "dockerfile_sha256": builder.digest(folder / "business.Dockerfile")}]}
            (folder / "build-inputs.json").write_text(json.dumps(inputs))
            image = {"Id": "sha256:" + "a" * 64, "Os": "linux", "Architecture": "amd64", "Config": {"Entrypoint": ["/usr/local/bin/una-server"]}}
            def fake_command(args, **kwargs):
                if args[1] == "cp":
                    return SimpleNamespace(returncode=1)
                if args[1] == "rm":
                    raise subprocess.CalledProcessError(1, args)
                return SimpleNamespace(returncode=0)
            with patch.object(builder, "run", side_effect=[json.dumps([image])] * 3 + ["b" * 64]), patch.object(builder.subprocess, "run", side_effect=fake_command):
                with self.assertRaisesRegex(RuntimeError, "制品提取失败"):
                    builder.build(folder, "approved")
            receipt = json.loads((folder / "artifacts/build-result.json").read_text())
            self.assertEqual(receipt["status"], "FAIL")
            self.assertEqual(receipt["error_type"], "RuntimeError")
            self.assertEqual(receipt["images"][0]["container_cleanup"], "BLOCKED")
            self.assertEqual(receipt["images"][0]["cleanup_error_type"], "CalledProcessError")

    def test_component_job_pulls_only_its_pinned_base_and_preserves_failure(self):
        with tempfile.TemporaryDirectory() as tmp, patch.object(builder, "preflight"):
            folder = pathlib.Path(tmp)
            runner = folder / "build-s59-candidate.py"
            runner.write_bytes(b"runner")
            images = []
            for name in ("business", "admin", "newapi"):
                with tarfile.open(folder / (name + ".tar"), "w"):
                    pass
                recipe = folder / (name + ".Dockerfile")
                recipe.write_bytes(b"fixed")
                images.append({"name": name, "context_sha256": builder.digest(folder / (name + ".tar")), "dockerfile_sha256": builder.digest(recipe)})
            node = "node@sha256:" + "e" * 64
            inputs = {"runner_sha256": builder.digest(runner), "source_commit": prepare.BASE, "fork_tree": prepare.FORK_TREE, "bases": {"node_image": node}, "images": images}
            (folder / "build-inputs.json").write_text(json.dumps(inputs))
            with patch.object(builder.subprocess, "run", side_effect=RuntimeError("synthetic-pull-failure")) as docker:
                with self.assertRaisesRegex(RuntimeError, "synthetic-pull-failure"):
                    builder.build(folder, "approved", "admin")
            docker.assert_called_once_with(["docker", "pull", "--platform=linux/amd64", node], check=True)
            self.assertFalse((folder / "artifacts/business-context").exists())
            self.assertFalse((folder / "artifacts/newapi-context").exists())
            receipt = json.loads((folder / "artifacts/build-result.json").read_text())
            self.assertEqual(receipt["status"], "FAIL")
            self.assertEqual(receipt["error_type"], "RuntimeError")


if __name__ == "__main__":
    unittest.main()
