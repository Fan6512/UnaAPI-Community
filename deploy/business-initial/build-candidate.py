#!/usr/bin/env python3
"""Build-only candidate helper: export fixed Git inputs, then build one image.

Run prepare on a trusted checkout; transfer the small input directory to an
approved Linux builder. The build subcommand uses the local default Buildx
builder only; the trusted exporter manifest digest is required separately.
No deploy, push, prune,
container start, or production access. Runtime acceptance is separate.
Python 3.12+ is required on the builder (tarfile data extraction filter).
"""
import argparse
import hashlib
import json
import os
from pathlib import Path
import platform
import re
import subprocess
import sys
import tarfile
import tempfile

PLATFORM = "linux/amd64"
BUSINESS_CONTEXT = ["services/business-api", ":(exclude)services/business-api/test-artifacts"]
SPECS = {
    "business": ("deploy/api-key-poc/Dockerfile.business-api", BUSINESS_CONTEXT, "."),
    "worker": ("deploy/business-initial/Dockerfile.worker", BUSINESS_CONTEXT, "."),
    "payment-reconcile-worker": ("deploy/payment-reconcile-worker/Dockerfile", BUSINESS_CONTEXT, "."),
    "gateway": ("deploy/openresty/Dockerfile.production", ["deploy/openresty"], "deploy/openresty"),
    "fork": ("integrations/new-api/release/Dockerfile.backend", [], "."),
    "admin": ("deploy/business-initial/Dockerfile.admin", ["package.json", "pnpm-lock.yaml", "pnpm-workspace.yaml", "apps/admin"], "."),
    "console": ("deploy/business-initial/Dockerfile.console", ["package.json", "pnpm-lock.yaml", "pnpm-workspace.yaml", "apps/console"], "."),
}
DIGEST = re.compile(r"[A-Za-z0-9][A-Za-z0-9._:/-]*@sha256:[0-9a-f]{64}")


def run(*args):
    return subprocess.check_output(args, text=True).strip()


def git(repo, *args):
    return subprocess.check_output(["git", "-C", str(repo), *args])


def sha(path):
    with path.open("rb") as f:
        return hashlib.file_digest(f, "sha256").hexdigest()


def write_json(path, value):
    with path.open("x", encoding="utf-8") as f:
        json.dump(value, f, indent=2, ensure_ascii=True)
        f.write("\n")


def archive(repo, rev, paths, dest):
    with dest.open("xb") as f:
        subprocess.run(["git", "-C", str(repo), "-c", "core.autocrlf=false",
                        "-c", "core.eol=lf", "archive", "--format=tar", rev, *paths],
                       stdout=f, check=True)


def pinned(value):
    if not value or not DIGEST.fullmatch(value):
        raise ValueError("base image must be repository@sha256:digest")
    return value


def build_args(a, manifest):
    go = {"GO_IMAGE": a.go_image, "GOPROXY": a.goproxy, "GOSUMDB": "sum.golang.org"}
    if a.component in ("business", "worker"):
        return {**go, "GO_IMAGE": pinned(a.go_image), "RUNTIME_IMAGE": pinned(a.runtime_image),
                **({"SOURCE_COMMIT": a.ref} if a.component == "worker" else {})}
    if a.component == "payment-reconcile-worker":
        # This Dockerfile already pins both FROM images.
        return {"SOURCE_COMMIT": a.ref}
    if a.component == "gateway":
        return {"OPENRESTY_IMAGE": pinned(a.openresty_image)}
    if a.component == "fork":
        return {**go, "GO_IMAGE": pinned(a.go_image),
                "UPSTREAM_COMMIT": manifest["upstream"]["commit"], "RESULT_TREE": manifest["fork"]["tree"]}
    return {"NODE_IMAGE": pinned(a.node_image),
            **({"NEXT_PUBLIC_WECHAT_LOGIN_ENABLED": a.wechat_login} if a.component == "console" else {})}


def prepare(a):
    if not re.fullmatch(r"[0-9a-f]{40}", a.ref):
        raise ValueError("--ref must be a full commit SHA")
    if git(a.repo, "rev-parse", a.ref + "^{commit}").decode().strip() != a.ref:
        raise ValueError("source commit mismatch")
    recipe, paths, subdir = SPECS[a.component]
    dockerfile = git(a.repo, "show", a.ref + ":" + recipe)
    manifest = json.loads(git(a.repo, "show", a.ref + ":integrations/new-api/manifest.json"))
    args = build_args(a, manifest)
    # Check literal FROM pins too (e.g. payment worker); stage aliases are allowed.
    bases = []
    aliases = set()
    for line in dockerfile.decode().splitlines():
        words = line.strip().split()
        if not words or words[0].upper() != "FROM":
            continue
        image = words[1]
        if image.startswith("${") and image.endswith("}"):
            image = args[image[2:-1]]
        if image != "scratch" and image not in aliases:
            bases.append(pinned(image))
        if len(words) >= 4 and words[-2].upper() == "AS":
            aliases.add(words[-1])
    source, rev = a.repo, a.ref
    fork = None
    if a.component == "fork":
        if not a.fork_repo:
            raise ValueError("--fork-repo is required for fork")
        source, rev = a.fork_repo, manifest["fork"]["commit"]
        if git(source, "rev-parse", "HEAD").decode().strip() != rev:
            raise ValueError("materialize the fixed Fork commit first")
        if git(source, "rev-parse", "HEAD^{tree}").decode().strip() != manifest["fork"]["tree"]:
            raise ValueError("Fork tree mismatch")
        # Reuse the existing release verifier against the exact tracked input
        # files; never copy a dirty local worktree into the build context.
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            archive(a.repo, a.ref, ["integrations/new-api"], root / "integration.tar")
            with tarfile.open(root / "integration.tar") as tar:
                tar.extractall(root, filter="data")
            release = root / "integrations/new-api/release"
            bundle = root / "integrations/new-api/artifacts/fork-candidate.bundle"
            git(source, "bundle", "verify", str(bundle))
            fork = json.loads(run(sys.executable, str(release / "release.py"), "verify",
                                  "--repo", str(root), "--source", str(source),
                                  "--sbom", str(release / "new-api.cdx.json")))
    a.output.mkdir(parents=True, exist_ok=False)
    context, recipe_file = a.output / "context.tar", a.output / "Dockerfile"
    archive(source, rev, paths, context)
    recipe_file.write_bytes(dockerfile)
    receipt = {
        "component": a.component, "source_commit": a.ref,
        "source_tree": git(a.repo, "rev-parse", a.ref + "^{tree}").decode().strip(),
        "context_sha256": sha(context), "dockerfile_sha256": sha(recipe_file),
        "tool_sha256": sha(Path(__file__)), "context_subdir": subdir, "dockerfile_path": recipe,
        "platform": PLATFORM, "build_args": args, "base_images": bases,
        "fork": fork, "status": "INPUTS_PREPARED",
    }
    write_json(a.output / "inputs.json", receipt)
    print(a.output / "inputs.json")


def preflight(host):
    if platform.system() != "Linux" or platform.machine() not in ("x86_64", "amd64"):
        raise ValueError("requires approved Linux amd64 builder")
    if platform.node() != host or any(os.path.lexists(marker) for marker in (
            "/opt/unaapi-business", "/var/www/unaapi/current")):
        raise ValueError("wrong builder or production marker present")
    if any(os.environ.get(k) for k in ("DOCKER_HOST", "DOCKER_CONTEXT", "DOCKER_TLS_VERIFY")):
        raise ValueError("Docker endpoint override forbidden")
    if run("docker", "context", "show") != "default":
        raise ValueError("requires default Docker context")
    context = json.loads(run("docker", "context", "inspect", "default"))[0]
    if context["Endpoints"]["docker"]["Host"] != "unix:///var/run/docker.sock":
        raise ValueError("requires local Docker daemon")
    if run("docker", "ps", "-aq", "--filter", "label=com.docker.compose.project=unaapi-business"):
        raise ValueError("production Compose present")


def build(a):
    root = a.inputs
    manifest_bytes = (root / "inputs.json").read_bytes()
    manifest_sha256 = hashlib.sha256(manifest_bytes).hexdigest()
    if manifest_sha256 != a.expected_inputs_sha256:
        raise ValueError("inputs.json SHA-256 does not match independently supplied digest")
    record = json.loads(manifest_bytes)
    preflight(a.approved_builder_hostname)
    if record["component"] not in SPECS or record["platform"] != PLATFORM:
        raise ValueError("unexpected build input")
    if record["context_subdir"] != SPECS[record["component"]][2]:
        raise ValueError("unexpected context subdirectory")
    for path, key in ((root / "context.tar", "context_sha256"),
                      (root / "Dockerfile", "dockerfile_sha256"),
                      (Path(__file__), "tool_sha256")):
        if sha(path) != record[key]:
            raise ValueError("input hash mismatch: " + path.name)
    result = root / "build-result.json"
    if result.exists():
        raise ValueError("result already exists; use a new input directory for a new attempt")
    # The expected manifest digest must come from the trusted exporter,
    # independently of the transferred input directory.
    for image in record["base_images"]:
        pinned(image)
    tag = ("unaapi/candidate-" + record["component"] + ":" +
           record["source_commit"][:12] + "-" + manifest_sha256[:12])
    record["inputs_sha256"] = manifest_sha256
    record["status"] = "BUILD_FAILED"
    try:
        with tempfile.TemporaryDirectory(prefix="context-", dir=root) as temp:
            context = Path(temp)
            with tarfile.open(root / "context.tar") as tar:
                tar.extractall(context, filter="data")
            recipe = context / record["context_subdir"] / ".unaapi-candidate.Dockerfile"
            with recipe.open("xb") as f:
                f.write((root / "Dockerfile").read_bytes())
            cmd = ["docker", "buildx", "build", "--builder", "default", "--load",
                   "--platform", PLATFORM, "--label",
                   "org.opencontainers.image.revision=" + record["source_commit"],
                   "-f", str(recipe), "-t", tag]
            # Fork Dockerfile labels its revision with upstream identity; keep
            # that existing contract and put UnaAPI source identity separately.
            if record["component"] == "fork":
                cmd[cmd.index("org.opencontainers.image.revision=" + record["source_commit"])] = (
                    "com.unaapi.source-commit=" + record["source_commit"])
            for key, value in record["build_args"].items():
                cmd += ["--build-arg", key + "=" + value]
            subprocess.run(cmd + [str(recipe.parent)], check=True)
        actual = json.loads(run("docker", "image", "inspect", tag))[0]
        if (actual["Os"], actual["Architecture"]) != ("linux", "amd64"):
            raise ValueError("image platform mismatch")
        record.update(status="IMAGE_BUILT_RUNTIME_NOT_RUN", image_id=actual["Id"],
                      tag=tag, repo_digests=actual.get("RepoDigests", []),
                      entrypoint=actual["Config"].get("Entrypoint"),
                      cmd=actual["Config"].get("Cmd"))
    finally:
        write_json(result, record)
    print(result)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="command", required=True)
    p = sub.add_parser("prepare")
    p.add_argument("--repo", type=lambda s: Path(s).resolve(), required=True)
    p.add_argument("--ref", required=True)
    p.add_argument("--component", choices=SPECS, required=True)
    p.add_argument("--output", type=lambda s: Path(s).resolve(), required=True)
    p.add_argument("--fork-repo", type=lambda s: Path(s).resolve())
    for option in ("go-image", "runtime-image", "node-image", "openresty-image"):
        p.add_argument("--" + option)
    p.add_argument("--goproxy", choices=("https://proxy.golang.org,direct", "https://goproxy.cn"), default="https://proxy.golang.org,direct")
    p.add_argument("--wechat-login", choices=("true", "false"), default="false")
    b = sub.add_parser("build")
    b.add_argument("--inputs", type=lambda s: Path(s).resolve(), required=True)
    b.add_argument("--approved-builder-hostname", required=True)
    b.add_argument("--expected-inputs-sha256", required=True,
                   help="trusted exporter inputs.json SHA-256, supplied separately")
    a = parser.parse_args()
    (prepare if a.command == "prepare" else build)(a)


if __name__ == "__main__":
    main()
