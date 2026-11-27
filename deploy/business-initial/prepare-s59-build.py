"""仅导出 S5.9 固定 Git 输入；不连接远端或执行 Docker。"""
import argparse
import hashlib
import json
import pathlib
import shutil
import subprocess

BASE = "bd6a4dc3b670587a059b439a81415bdff768893c"
BASE_TREE = "a056ff2f3e09daeafcc794f7ed469272cca5cdaf"
FORK_TREE = "8648621a1ee01254cea7d34c5f78e522c3386b8c"
P09_BASE = "e886330b0b69ed050cb0f51cc3759ef05e52fdd2"
P09_TREE = "55570097fdc33b6181c6474d6cce9c521c81c639"
ROOT = pathlib.Path(__file__).resolve().parents[2]


def git(repo, *args):
    return subprocess.check_output(["git", "-C", str(repo), *args])


def sha(raw):
    return hashlib.sha256(raw).hexdigest()


def prepare(output, fork_repo):
    if output.exists():
        raise ValueError("输出目录已存在，拒绝覆盖")
    if git(ROOT, "rev-parse", BASE + "^{tree}").decode().strip() != BASE_TREE:
        raise ValueError("固定候选对象不匹配")
    if git(fork_repo, "rev-parse", "HEAD^{tree}").decode().strip() != FORK_TREE:
        raise ValueError("fork Git tree 不匹配")
    manifest = json.loads(git(ROOT, "show", BASE + ":integrations/new-api/manifest.json"))
    for patch in manifest["patches"]:
        raw = git(ROOT, "show", BASE + ":integrations/new-api/patches/" + patch["file"])
        if sha(raw) != patch["sha256"]:
            raise ValueError("fork 补丁摘要不匹配")
    # 只归档 Dockerfile 实际需要的固定路径，避免携带脏文件、备案资料或凭据。
    specs = [
        ("business", ROOT, BASE, ["services/business-api"], "deploy/api-key-poc/Dockerfile.business-api"),
        ("admin", ROOT, BASE, ["package.json", "pnpm-lock.yaml", "pnpm-workspace.yaml", "apps/admin"], "deploy/business-initial/Dockerfile.admin"),
        ("newapi", fork_repo, FORK_TREE, [], "integrations/new-api/release/Dockerfile.backend"),
    ]
    return export_inputs(output, specs, BASE, FORK_TREE)


def prepare_p09(output):
    if output.exists():
        raise ValueError("输出目录已存在，拒绝覆盖")
    if git(ROOT, "rev-parse", P09_BASE + "^{tree}").decode().strip() != P09_TREE:
        raise ValueError("固定 P09 候选对象不匹配")
    specs = [
        ("business", ROOT, P09_BASE, ["services/business-api"], "deploy/api-key-poc/Dockerfile.business-api"),
        ("console", ROOT, P09_BASE, ["package.json", "pnpm-lock.yaml", "pnpm-workspace.yaml", "apps/console"], "deploy/business-initial/Dockerfile.console"),
    ]
    return export_inputs(output, specs, P09_BASE, None)


def export_inputs(output, specs, source_commit, fork_tree):
    output.mkdir(parents=True, mode=0o700)
    inputs = {"source_commit": source_commit, "fork_tree": fork_tree, "platform": "linux/amd64", "images": [],
              "goproxy": "https://goproxy.cn" if source_commit == P09_BASE else "https://proxy.golang.org,direct"}
    for name, repo, revision, paths, recipe in specs:
        archive = git(repo, "archive", "--format=tar", revision, *paths)
        dockerfile = git(ROOT, "show", source_commit + ":" + recipe)
        (output / (name + ".tar")).write_bytes(archive)
        (output / (name + ".Dockerfile")).write_bytes(dockerfile)
        inputs["images"].append({"name": name, "context_sha256": sha(archive), "dockerfile_sha256": sha(dockerfile), "recipe": recipe})
    installer = git(ROOT, "show", source_commit + ":deploy/business-initial/install-release.sh").decode()
    import re
    inputs["bases"] = {key: re.search(r"^" + key + r"='([^']+)'", installer, re.M).group(1) for key in ("go_image", "runtime_image", "node_image")}
    runner = pathlib.Path(__file__).with_name("build-s59-candidate.py")
    shutil.copyfile(runner, output / runner.name)
    inputs["runner_sha256"] = sha(runner.read_bytes())
    (output / "build-inputs.json").write_text(json.dumps(inputs, indent=2) + "\n", encoding="utf-8")
    return inputs


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", type=pathlib.Path, required=True)
    parser.add_argument("--fork-repo", type=pathlib.Path)
    parser.add_argument("--p09", action="store_true", help="固定 e886330，只导出 Business/Console")
    args = parser.parse_args()
    if args.p09:
        result = prepare_p09(args.output.resolve())
    else:
        if args.fork_repo is None:
            parser.error("legacy S5.9 requires --fork-repo")
        result = prepare(args.output.resolve(), args.fork_repo.resolve())
    print(json.dumps({"status": "INPUTS_PREPARED_IMAGES_NOT_BUILT", "output": str(args.output), "components": [x["name"] for x in result["images"]]}))
