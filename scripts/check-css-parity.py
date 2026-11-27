#!/usr/bin/env python3
"""Inventory (and optionally gate) CSS token bypasses.

Rules from the UI typography plan:
* font-family declarations must use a var(--...) token;
* hex/rgb color literals are allowed only inside a :root block.

The default mode is an inventory so legacy findings can be triaged. CI can
use --check to make any finding fail the command.
"""

from __future__ import annotations

import argparse
import re
import sys
from dataclasses import dataclass
from pathlib import Path


FONT_RE = re.compile(r"\bfont-family\s*:\s*([^;{}]+)", re.IGNORECASE)
COLOR_RE = re.compile(r"(?<![\w-])(?:#[0-9a-fA-F]{3,8}\b|rgba?\s*\()")


@dataclass(frozen=True)
class Finding:
    path: Path
    line: int
    kind: str
    detail: str


def without_comments(css: str) -> str:
    return re.sub(r"/\*.*?\*/", lambda m: "\n" * m.group(0).count("\n"), css, flags=re.DOTALL)


def root_depths(css: str) -> list[bool]:
    """Return whether each character is inside a selector containing :root."""
    result = [False] * len(css)
    stack: list[bool] = []
    selector_start = 0
    i = 0
    while i < len(css):
        char = css[i]
        if char == "{":
            selector = css[selector_start:i]
            is_root = ":root" in selector
            stack.append(is_root or (stack[-1] if stack else False))
        elif char == "}":
            if stack:
                stack.pop()
            selector_start = i + 1
        elif char == ";" and not stack:
            selector_start = i + 1
        result[i] = bool(stack and stack[-1])
        i += 1
    return result


def line_number(text: str, index: int) -> int:
    return text.count("\n", 0, index) + 1


def scan_css(path: Path) -> list[Finding]:
    original = path.read_text(encoding="utf-8")
    css = without_comments(original)
    roots = root_depths(css)
    findings: list[Finding] = []

    for match in FONT_RE.finditer(css):
        value = match.group(1).strip()
        if not re.fullmatch(r"var\(--[A-Za-z0-9_-]+\)", value):
            findings.append(Finding(path, line_number(original, match.start()), "font-family", value))

    for match in COLOR_RE.finditer(css):
        if not roots[match.start()]:
            findings.append(Finding(path, line_number(original, match.start()), "color-literal", match.group(0)))
    return findings


def css_files(paths: list[Path]) -> list[Path]:
    files: list[Path] = []
    for path in paths:
        if path.is_file() and path.suffix.lower() == ".css":
            files.append(path)
        elif path.is_dir():
            files.extend(sorted(p for p in path.rglob("*.css") if p.is_file()))
    return sorted(set(files))


def self_test() -> None:
    import tempfile

    with tempfile.TemporaryDirectory() as directory:
        path = Path(directory) / "fixture.css"
        path.write_text(":root { color: #fff; } .x { color: #000; font-family: Arial; } .y { font-family: var(--sans); }", encoding="utf-8")
        findings = scan_css(path)
        assert [(item.kind, item.detail) for item in findings] == [("font-family", "Arial"), ("color-literal", "#000")]
    print("CSS parity self-test: PASS")


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("paths", nargs="*", type=Path, help="CSS files or directories (default: apps/site apps/console apps/admin)")
    parser.add_argument("--check", action="store_true", help="exit 1 when findings exist")
    parser.add_argument("--verbose", action="store_true", help="print every finding")
    parser.add_argument("--self-test", action="store_true", help="run parser self-test")
    args = parser.parse_args()
    if args.self_test:
        self_test()
        return 0

    files = css_files(args.paths or [Path("apps/site"), Path("apps/console"), Path("apps/admin")])
    findings = [finding for path in files for finding in scan_css(path)]
    by_kind = {kind: sum(item.kind == kind for item in findings) for kind in ("font-family", "color-literal")}
    print(f"CSS parity inventory: files={len(files)} font-family violations={by_kind['font-family']} color-literal violations={by_kind['color-literal']}")
    if args.verbose:
        for item in findings:
            print(f"{item.path}:{item.line}: {item.kind}: {item.detail}")
    if args.check and findings:
        print("CSS parity check: FAIL (use inventory mode to triage legacy findings)")
        return 1
    print("CSS parity check: PASS" if args.check else "CSS parity inventory: PASS")
    return 0


if __name__ == "__main__":
    sys.exit(main())
