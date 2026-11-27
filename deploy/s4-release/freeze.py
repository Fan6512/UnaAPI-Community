"""Freeze the measured S4 migrator and Git-object SQL bytes; never execute them."""
import argparse
import hashlib
import json
from pathlib import Path
import re
import subprocess


SOURCE = "49909f9e32afd617213a05abb5dd4b834859dcc9"
BINARY_SHA256 = "ff922c09b9099c5b09bc8eb4a99a6efa82ff86b610aaa4b80b5dbc8f65d340ab"
SQL35 = "0035_channel_mirror_operations.sql"
SQL35_SHA256 = "1c2da5c894d2082a3b8eec0e7c39fee831a1fff3a78fd4d3bd8f7c388477db05"
RUNTIME_IMAGE = "mysql:8.4.10@sha256:870634c634aae968ea1a93e5c094a14e00c692da2ee9bed956b3dfcc7bd08cb0"
MIGRATIONS = "services/business-api/migrations"
ROOT = Path(__file__).resolve().parents[2]


def git(*args):
    return subprocess.check_output(["git", "-C", str(ROOT), *args])


def freeze(binary, output, image):
    binary, output = Path(binary), Path(output)
    if output.exists():
        raise FileExistsError("output_exists")
    if image != RUNTIME_IMAGE:
        raise ValueError("runtime_image_digest")
    content = binary.read_bytes()
    if hashlib.sha256(content).hexdigest() != BINARY_SHA256:
        raise ValueError("binary_sha256")
    # ELF64, little endian, AMD64. The measured hash is the authoritative identity.
    if content[:6] != b"\x7fELF\x02\x01" or content[18:20] != b"\x3e\x00":
        raise ValueError("binary_linux_amd64")
    entries = git("ls-tree", "--name-only", f"{SOURCE}:{MIGRATIONS}").decode().splitlines()
    # The fixed tree also has verification/, which is not a migrator input.
    names = [name for name in entries if name != "verification"]
    if len(names) != 37 or SQL35 not in names or any(not re.fullmatch(r"[0-9]{4}_[a-z0-9_]+\.sql", n) for n in names):
        raise ValueError("migration_manifest")
    sql = {name: git("show", f"{SOURCE}:{MIGRATIONS}/{name}") for name in names}
    manifest = {name: hashlib.sha256(value).hexdigest() for name, value in sql.items()}
    if manifest[SQL35] != SQL35_SHA256:
        raise ValueError("sql35_sha256")
    receipt = {"schema_version": 1, "migrator_source_sha": SOURCE,
               "migrator_binary_sha256": BINARY_SHA256, "platform": "linux/amd64",
               "runtime_image": image, "migration_manifest": manifest,
               "binary_reference_run_id": "39032260950", "binary_reference_attempt": 1,
               "package_origin": "local_freeze_of_hash_matched_binary_and_git_objects",
               "runtime_image_execution": "NOT_VERIFIED", "production_release": "BLOCKED"}
    # Publish receipt last: a partial package must never appear complete.
    output.mkdir(parents=True)
    (output / "migrations").mkdir()
    (output / "only35").mkdir()
    (output / "migrator").write_bytes(content)
    (output / "migrator").chmod(0o555)
    for name, value in sql.items():
        (output / "migrations" / name).write_bytes(value)
    (output / "only35" / SQL35).write_bytes(sql[SQL35])
    (output / "package.json").write_text(json.dumps(receipt, indent=2) + "\n", encoding="utf-8")
    return receipt


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--runtime-image", default=RUNTIME_IMAGE)
    args = parser.parse_args()
    receipt = freeze(args.binary, args.output, args.runtime_image)
    print(json.dumps({"binary_sha256": receipt["migrator_binary_sha256"], "migration_count": len(receipt["migration_manifest"])}))
