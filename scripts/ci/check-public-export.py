#!/usr/bin/env python3
"""Enforce the exact tracked-file allowlist for the public repository."""

from __future__ import annotations

import argparse
import fnmatch
import subprocess
import sys
from pathlib import PurePosixPath
from typing import Iterable

ALLOWLIST = "policies/public-export/allowlist.txt"

# Generic local-agent/workspace folders and private-data staging areas.
BLOCKED_COMPONENTS = {
    ".git",
    ".agents",
    ".claude",
    ".codex",
    ".codebuddy",
    ".workbuddy",
    ".sanshu-memory",
    "private",
    "private-data",
    "personal-data",
    "secrets",
    "credentials",
    "backups",
    "snapshots",
    "inbox",
}
BLOCKED_NAMES = {
    ".gitmodules",
    ".env",
    ".npmrc",
    ".pypirc",
    ".netrc",
    "id_rsa",
    "id_ed25519",
    "known_hosts",
}
BLOCKED_PATTERNS = (
    "*.pem",
    "*.key",
    "*.p12",
    "*.pfx",
    "*.jks",
    "*.keystore",
    "*.tfstate",
    "*.tfstate.*",
    "*.log",
    "*.dump",
    "*.bak",
    "*.backup",
    "*.old",
)
SAFE_EVIDENCE_README = "runtime/evidence/README.md"


def parse_allowlist(content: str) -> tuple[set[str], list[str]]:
    paths: set[str] = set()
    errors: list[str] = []
    for line_number, raw in enumerate(content.splitlines(), 1):
        if not raw.strip() or raw.lstrip().startswith("#"):
            continue
        entry = raw
        if entry in paths:
            errors.append(f"line {line_number}: duplicate path: {entry}")
        paths.add(entry)
    return paths, errors


def validate_path(path: str) -> list[str]:
    errors: list[str] = []
    if not path or path != path.strip():
        return ["empty path or surrounding whitespace"]
    if "\\" in path:
        errors.append("path must use forward slashes")
    pure = PurePosixPath(path)
    if (pure.is_absolute() or pure.as_posix() != path or ".." in pure.parts
            or "." in pure.parts or any(ord(ch) < 32 or ord(ch) == 127 for ch in path)
            or (len(path) >= 2 and path[1] == ":")):
        errors.append("path must be normalized and repository-relative")
    if path.endswith("/"):
        errors.append("allowlist entries must identify files, not directories")

    parts = pure.parts
    if any(part.lower() in BLOCKED_COMPONENTS for part in parts):
        errors.append("path is in a blocked local/private-data area")
    name = pure.name.lower()
    if name in BLOCKED_NAMES:
        errors.append("path names a local credential/configuration file")
    if ((name.startswith(".env.") or ".env." in name or name.endswith(".env"))
            and not name.endswith(".env.example")) or name == ".env":
        errors.append("only .env.example may be tracked as an environment template")
    if path != SAFE_EVIDENCE_README and "evidence" in {part.lower() for part in parts[:-1]}:
        errors.append("evidence directories are not public export inputs")
    if any(fnmatch.fnmatchcase(name, pattern) for pattern in BLOCKED_PATTERNS):
        errors.append("path has a private key, backup, log, or state-file extension")
    return errors


def read_tracked_paths() -> set[str]:
    result = subprocess.run(
        ["git", "ls-files", "-z"],
        check=True,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
    )
    return {item.decode("utf-8", errors="strict") for item in result.stdout.split(b"\0") if item}


def validate_index_entries(data: bytes) -> list[str]:
    errors: list[str] = []
    for item in data.split(b"\0"):
        if not item:
            continue
        metadata, raw_path = item.split(b"\t", 1)
        mode, _, stage = metadata.split(b" ")
        path = raw_path.decode("utf-8", errors="strict")
        if mode not in (b"100644", b"100755") or stage != b"0":
            errors.append(f"{path}: only regular, resolved tracked files are allowed")
    return errors


def read_index_errors() -> list[str]:
    result = subprocess.run(
        ["git", "ls-files", "--stage", "-z"],
        check=True,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
    )
    return validate_index_entries(result.stdout)


def compare_inventory(allowlisted: Iterable[str], tracked: Iterable[str]) -> list[str]:
    allowed = set(allowlisted)
    actual = set(tracked)
    errors = [f"unlisted tracked path: {path}" for path in sorted(actual - allowed)]
    errors.extend(f"stale allowlist path: {path}" for path in sorted(allowed - actual))
    return errors


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--allowlist", default=ALLOWLIST)
    args = parser.parse_args()

    try:
        with open(args.allowlist, "r", encoding="utf-8") as stream:
            allowlisted, parse_errors = parse_allowlist(stream.read())
        tracked = read_tracked_paths()
        errors = list(parse_errors)
        errors.extend(compare_inventory(allowlisted, tracked))
        for path in sorted(allowlisted | tracked):
            for issue in validate_path(path):
                errors.append(f"{path}: {issue}")
        errors.extend(read_index_errors())
    except (OSError, UnicodeError, ValueError, subprocess.CalledProcessError) as exc:
        print(f"public export policy: ERROR: {exc}", file=sys.stderr)
        return 2

    if errors:
        for error in errors:
            print(f"PUBLIC_EXPORT_POLICY_FAIL: {error}", file=sys.stderr)
        return 1

    print(f"PUBLIC_EXPORT_POLICY_PASS: {len(tracked)} tracked paths exactly match {args.allowlist}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
