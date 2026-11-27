#!/usr/bin/env python3
"""验证并打包固定 Una NewAPI 后端 fork 的发行材料。"""

from __future__ import annotations

import argparse
import gzip
import hashlib
import io
import json
import shutil
import subprocess
import tarfile
from pathlib import Path


LICENSE_FILES = ("LICENSE", "NOTICE", "THIRD-PARTY-LICENSES.md")


def sha256(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as stream:
        for chunk in iter(lambda: stream.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def run_git(source: Path, *args: str) -> str:
    completed = subprocess.run(
        ["git", "-C", str(source), *args],
        check=True,
        capture_output=True,
        text=True,
        encoding="utf-8",
    )
    return completed.stdout.strip()


def run_git_bytes(source: Path, *args: str) -> bytes:
    return subprocess.run(
        ["git", "-C", str(source), *args],
        check=True,
        capture_output=True,
    ).stdout


def load_json(path: Path) -> dict:
    with path.open("r", encoding="utf-8") as stream:
        return json.load(stream)


def verify(repo: Path, source: Path, sbom: Path) -> dict:
    manifest = load_json(repo / "integrations/new-api/manifest.json")
    release_dir = repo / "integrations/new-api/release"
    expected_tree = manifest["fork"]["tree"]
    actual_tree = run_git(source, "rev-parse", "HEAD^{tree}")
    if actual_tree != expected_tree:
        raise ValueError(f"fork tree mismatch: expected {expected_tree}, got {actual_tree}")

    actual_commit = run_git(source, "rev-parse", "HEAD")
    if actual_commit != manifest["fork"]["commit"]:
        raise ValueError("fork commit mismatch")
    run_git(source, "merge-base", "--is-ancestor", manifest["upstream"]["commit"], "HEAD")

    artifact_dir = repo / "integrations/new-api/artifacts"
    expected_names = [item["file"] for item in manifest["artifacts"]]
    if sorted(expected_names) != sorted(item.name for item in artifact_dir.iterdir()):
        raise ValueError("artifact directory does not exactly match manifest artifact list")
    for artifact in manifest["artifacts"]:
        if Path(artifact["file"]).name != artifact["file"] or artifact["format"] != "git-bundle":
            raise ValueError("invalid fork artifact")
        if sha256(artifact_dir / artifact["file"]) != artifact["sha256"]:
            raise ValueError(f"artifact hash mismatch: {artifact['file']}")

    license_hashes: dict[str, str] = {}
    for name in LICENSE_FILES:
        retained = release_dir / "licenses" / name
        if not retained.is_file():
            raise ValueError(f"retained license missing: {retained}")
        if run_git_bytes(source, "show", f"HEAD:{name}") != retained.read_bytes():
            raise ValueError(f"retained license differs from fixed upstream: {name}")
        license_hashes[name] = sha256(retained)

    modifications = load_json(release_dir / "una-modifications.json")
    actual_files = sorted(
        line
        for line in run_git(source, "diff", "--name-only", manifest["upstream"]["commit"], "HEAD").splitlines()
        if line
    )
    if modifications.get("files") != actual_files:
        raise ValueError("Una modification file list differs from the materialized fork")
    if modifications.get("result_tree") != expected_tree:
        raise ValueError("Una modification result tree differs from manifest")
    if modifications.get("upstream_commit") != manifest["upstream"]["commit"]:
        raise ValueError("Una modification upstream differs from manifest")
    if modifications.get("fork_commit") != actual_commit:
        raise ValueError("Una modification fork commit differs from manifest")

    bom = load_json(sbom)
    if bom.get("bomFormat") != "CycloneDX" or not str(bom.get("specVersion", "")).startswith("1."):
        raise ValueError("SBOM must be CycloneDX 1.x JSON")
    components = bom.get("components")
    if not isinstance(components, list) or not components:
        raise ValueError("SBOM contains no components")

    return {
        "upstream_commit": manifest["upstream"]["commit"],
        "result_tree": expected_tree,
        "fork_commit": actual_commit,
        "artifacts": manifest["artifacts"],
        "licenses": license_hashes,
        "sbom_sha256": sha256(sbom),
        "modification_count": len(actual_files),
    }


def add_tree_to_tar(archive: tarfile.TarFile, source: Path) -> None:
    # 逐个读取 Git blob，完全绕过 checkout/export 的行尾转换。
    entries = []
    directories = {Path("new-api-source")}
    for raw_entry in run_git_bytes(source, "ls-tree", "-rz", "HEAD").split(b"\0"):
        if not raw_entry:
            continue
        header, raw_name = raw_entry.split(b"\t", 1)
        mode, object_type, object_id = header.decode("ascii").split()
        if object_type != "blob":
            raise ValueError(f"unsupported Git tree entry type: {object_type}")
        relative = Path(raw_name.decode("utf-8"))
        target = Path("new-api-source") / relative
        directories.update(target.parents)
        entries.append((target, mode, object_id))

    for directory in sorted(directories, key=lambda item: (len(item.parts), item.as_posix())):
        info = tarfile.TarInfo(directory.as_posix() + "/")
        info.type = tarfile.DIRTYPE
        info.mode = 0o755
        info.uid = info.gid = info.mtime = 0
        info.uname = info.gname = "root"
        archive.addfile(info)

    for target, mode, object_id in sorted(entries, key=lambda item: item[0].as_posix()):
        payload = run_git_bytes(source, "cat-file", "blob", object_id)
        info = tarfile.TarInfo(target.as_posix())
        info.uid = info.gid = info.mtime = 0
        info.uname = info.gname = "root"
        if mode == "120000":
            info.type = tarfile.SYMTYPE
            info.mode = 0o777
            info.linkname = payload.decode("utf-8")
            archive.addfile(info)
            continue
        info.mode = 0o755 if mode == "100755" else 0o644
        info.size = len(payload)
        archive.addfile(info, io.BytesIO(payload))


def package(
    repo: Path,
    source: Path,
    sbom: Path,
    output: Path,
    image_id: str,
    image_ref: str,
    base_images: list[str],
) -> dict:
    record = verify(repo, source, sbom)
    output.mkdir(parents=True, exist_ok=False)
    shutil.copytree(repo / "integrations/new-api/release/licenses", output / "licenses")
    shutil.copy2(repo / "integrations/new-api/release/una-modifications.json", output / "una-modifications.json")
    shutil.copy2(sbom, output / "new-api.cdx.json")

    archive_path = output / "new-api-corresponding-source.tar.gz"
    with archive_path.open("wb") as raw:
        with gzip.GzipFile(filename="", mode="wb", fileobj=raw, mtime=0) as compressed:
            with tarfile.open(fileobj=compressed, mode="w") as archive:
                add_tree_to_tar(archive, source)
    record["corresponding_source_sha256"] = sha256(archive_path)
    record["corresponding_source_file"] = archive_path.name
    if image_id:
        if not image_id.startswith("sha256:"):
            raise ValueError("image id must be a sha256 digest")
        record["backend_image"] = {"id": image_id, "reference": image_ref}
    if base_images:
        parsed_images = {}
        for value in base_images:
            name, separator, reference = value.partition("=")
            if not separator or "@sha256:" not in reference:
                raise ValueError("base images must use name=repository@sha256:digest")
            parsed_images[name] = reference
        record["base_images"] = parsed_images
    with (output / "release-record.json").open("w", encoding="utf-8", newline="\n") as stream:
        json.dump(record, stream, ensure_ascii=False, indent=2, sort_keys=True)
        stream.write("\n")
    return record


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("command", choices=("verify", "package"))
    parser.add_argument("--repo", type=Path, required=True)
    parser.add_argument("--source", type=Path, required=True)
    parser.add_argument("--sbom", type=Path, required=True)
    parser.add_argument("--output", type=Path)
    parser.add_argument("--image-id", default="")
    parser.add_argument("--image-ref", default="")
    parser.add_argument("--base-image", action="append", default=[])
    args = parser.parse_args()

    repo = args.repo.resolve()
    source = args.source.resolve()
    if args.command == "package":
        if args.output is None:
            parser.error("--output is required for package")
        result = package(
            repo,
            source,
            args.sbom.resolve(),
            args.output.resolve(),
            args.image_id,
            args.image_ref,
            args.base_image,
        )
    else:
        result = verify(repo, source, args.sbom.resolve())
    print(json.dumps(result, ensure_ascii=False, sort_keys=True))


if __name__ == "__main__":
    main()
