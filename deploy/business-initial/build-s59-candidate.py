"""仅在另行确认的隔离 Linux Builder 上运行；不部署、不启动服务、不推送镜像。"""
import argparse
import gzip
import hashlib
import json
import os
import pathlib
import platform
import re
import shutil
import subprocess
import tarfile


def run(*args):
    return subprocess.check_output(args).decode().strip()


def digest(path):
    value = hashlib.sha256()
    with path.open("rb") as source:
        for chunk in iter(lambda: source.read(1024 * 1024), b""):
            value.update(chunk)
    return value.hexdigest()


def preflight(expected_hostname):
    # 参数用于核对已批准目标，不能代替人对 Builder 身份和权限的确认。
    if platform.system() != "Linux" or platform.machine() not in ("x86_64", "amd64"):
        raise ValueError("需要已批准的 Linux amd64 Builder")
    # 连同悬空软链和停服后的 release 根一起拒绝，不能把停服生产机当作 Builder。
    if platform.node() != expected_hostname or os.path.lexists("/opt/unaapi-business"):
        raise ValueError("Builder 身份不匹配或存在生产部署标记")
    if any(os.environ.get(k) for k in ("DOCKER_HOST", "DOCKER_CONTEXT", "DOCKER_TLS_VERIFY")):
        raise ValueError("拒绝 Docker 环境覆盖")
    if run("docker", "context", "show") != "default":
        raise ValueError("需要本机 default Docker context")
    context = json.loads(run("docker", "context", "inspect", "default"))[0]
    if context["Endpoints"]["docker"]["Host"] != "unix:///var/run/docker.sock":
        raise ValueError("拒绝外部 Docker daemon")
    if run("docker", "ps", "-aq", "--filter", "label=com.docker.compose.project=unaapi-business"):
        raise ValueError("发现生产 Compose，禁止作为 Builder")


def build(root, expected_hostname, component=None):
    preflight(expected_hostname)
    inputs = json.loads((root / "build-inputs.json").read_text(encoding="utf-8"))
    goproxy = inputs.get("goproxy", "https://proxy.golang.org,direct")
    if goproxy not in ("https://proxy.golang.org,direct", "https://goproxy.cn"):
        raise ValueError("未批准的依赖下载代理")
    if digest(root / "build-s59-candidate.py") != inputs["runner_sha256"]:
        raise ValueError("构建脚本身份不匹配")
    for image in inputs["images"]:
        for suffix, key in ((".tar", "context_sha256"), (".Dockerfile", "dockerfile_sha256")):
            if digest(root / (image["name"] + suffix)) != image[key]:
                raise ValueError("构建输入摘要不匹配")
    out = root / "artifacts"
    out.mkdir(mode=0o700)  # 已有结果不覆盖；失败后保留现场，不自动重跑。
    selected = [image for image in inputs["images"] if component is None or image["name"] == component]
    if not selected:
        raise ValueError("构建组件不在固定输入中")
    receipt = {"source_commit": inputs["source_commit"], "fork_tree": inputs.get("fork_tree"), "status": "IN_PROGRESS", "bases": {}, "images": [], "runtime_contract_tests": "NOT_RUN", "goproxy": goproxy, "gosumdb": "sum.golang.org"}
    try:
        for image in selected:
            name = image["name"]
            context = out / (name + "-context")
            context.mkdir()
            with tarfile.open(root / (name + ".tar")) as archive:
                archive.extractall(context, filter="data")
            bases = inputs["bases"]
            args = ["docker", "build", "--platform=linux/amd64", "--pull=false", "--build-arg", "GOPROXY=" + goproxy, "--build-arg", "GOSUMDB=sum.golang.org"]
            keys = ("node_image",) if name in ("admin", "console") else (("go_image", "runtime_image") if name == "business" else ("go_image",))
            for key in keys:
                if not re.fullmatch(r"[^\s]+@sha256:[0-9a-f]{64}", bases[key]):
                    raise ValueError("基础镜像未固定摘要")
                subprocess.run(["docker", "pull", "--platform=linux/amd64", bases[key]], check=True)
                base = json.loads(run("docker", "image", "inspect", bases[key]))[0]
                if (base["Os"], base["Architecture"]) != ("linux", "amd64"):
                    raise ValueError("基础镜像实际平台不匹配")
                receipt["bases"][key] = {"reference": bases[key], "image_id": base["Id"], "repo_digests": base.get("RepoDigests"), "platform": "linux/amd64"}
                args.extend(["--build-arg", key.upper() + "=" + bases[key]])
            if name == "newapi":
                args.extend(["--build-arg", "RESULT_TREE=" + inputs["fork_tree"], "--build-arg", "UPSTREAM_COMMIT=7c28993f6bd9e92616f3f578212577f8b7c40b45"])
            tag = "unaapi/s59-" + name + ":" + inputs["source_commit"][:12]
            subprocess.run(args + ["-f", str(root / (name + ".Dockerfile")), "-t", tag, str(context)], check=True)
            actual = json.loads(run("docker", "image", "inspect", tag))[0]
            if (actual["Os"], actual["Architecture"]) != ("linux", "amd64"):
                raise ValueError("实际镜像平台不匹配")
            record = {"component": name, "image_id": actual["Id"], "repo_digests": actual.get("RepoDigests"), "entrypoint": actual["Config"].get("Entrypoint"), "cmd": actual["Config"].get("Cmd"), "platform": "linux/amd64", "binary_sha256": {}}
            expected = {"business": ["/usr/local/bin/una-server"], "newapi": ["/new-api"]}
            if name in expected and record["entrypoint"] != expected[name]:
                raise ValueError("实际镜像入口不匹配")
            if name in ("admin", "console") and "apps/" + name + "/server.js" not in " ".join(record["cmd"] or []):
                raise ValueError("standalone 启动合同不匹配")
            receipt["images"].append(record)
            # 只创建不启动的精确容器提取制品，不挂载目录、不注入 DSN 或生产凭据。
            cid = run("docker", "create", "--network=none", "--entrypoint=/bin/false", actual["Id"])
            if not re.fullmatch(r"[0-9a-f]{64}", cid):
                raise ValueError("容器 ID 不可验证")
            primary_error = None
            try:
                files = {"business": ["/usr/local/bin/una-server", "/usr/local/bin/una-worker", "/usr/local/bin/una-billing-ingest-worker", "/usr/local/bin/una-billing-settlement-worker", "/usr/local/bin/una-billing-reconcile-worker"], "admin": ["/app/apps/admin/server.js", "/app/server.js"], "console": ["/app/apps/console/server.js", "/app/server.js"], "newapi": ["/new-api"]}[name]
                for source in files:
                    target = out / (name + "-" + pathlib.PurePosixPath(source).name)
                    copied = subprocess.run(["docker", "cp", cid + ":" + source, str(target)], capture_output=True)
                    if copied.returncode and name in ("admin", "console") and not record["binary_sha256"] and source != files[-1]:
                        continue
                    if copied.returncode:
                        raise RuntimeError("制品提取失败")
                    record["binary_sha256"][source] = digest(target)
                    if name in ("admin", "console"):
                        break
            except Exception as error:
                primary_error = error
                record["extraction_error_type"] = type(error).__name__
            finally:
                try:
                    subprocess.run(["docker", "rm", "-v", cid], check=True)
                    ids = run("docker", "ps", "-aq", "--no-trunc")
                    if cid in ids.splitlines():
                        raise ValueError("构建采证容器仍有残留")
                    record["container_cleanup"] = "PASS"
                except Exception as error:
                    record["container_cleanup"] = "BLOCKED"
                    record["cleanup_error_type"] = type(error).__name__
                    if primary_error is None:
                        primary_error = error
            if primary_error is not None:
                raise primary_error
            archive_path = out / (name + "-image.tar.gz")
            # 流式压缩避免 Runner 同时保留两份完整镜像归档。
            with subprocess.Popen(["docker", "image", "save", actual["Id"]], stdout=subprocess.PIPE) as saved:
                with gzip.open(archive_path, "wb", compresslevel=1) as archive:
                    shutil.copyfileobj(saved.stdout, archive)
                if saved.wait():
                    raise RuntimeError("镜像导出失败")
            record["archive_file"] = archive_path.name
            record["archive_bytes"] = archive_path.stat().st_size
            record["archive_sha256"] = digest(archive_path)
        receipt["status"] = "IMAGES_BUILT_IDENTITY_RECORDED_RUNTIME_ACCEPTANCE_NOT_RUN"
    except Exception as error:
        receipt.update(status="FAIL", error_type=type(error).__name__)
        raise
    finally:
        (out / "build-result.json").write_text(json.dumps(receipt, indent=2) + "\n", encoding="utf-8")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--approved-builder-hostname", required=True)
    parser.add_argument("--component", choices=("business", "admin", "newapi", "console"))
    args = parser.parse_args()
    build(pathlib.Path(__file__).resolve().parent, args.approved_builder_hostname, args.component)
