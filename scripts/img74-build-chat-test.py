#!/usr/bin/env python3
"""Build ONLY the isolated Chat E2E test executable with a synthetic receipt."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile


def digest(data):
    return hashlib.sha256(data).hexdigest()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output_dir", type=Path, help="existing scratch directory outside the repository")
    args = parser.parse_args()
    repo = Path(__file__).resolve().parent.parent
    business = repo / "services/business-api"
    adapter = business / "internal/billing/image_adapters.go"
    fixtures = [business / "internal/isolation" / name for name in (
        "img74_gateway_e2e_test.go", "img002_final_large_test.go",
        "img002_final_profile_test.go", "p22_dynamic_pricing_test.go"
    )]
    output_dir = args.output_dir.resolve(strict=True)
    if not output_dir.is_dir() or output_dir == repo or repo in output_dir.parents:
        parser.error("output directory must be outside the repository")
    output = output_dir / "business-isolation.test"
    if output.exists() or output.is_symlink():
        parser.error("refusing to overwrite a test binary")

    source = adapter.read_bytes()
    empty = b"var imageAdapterReceipts = map[string]ImageAdapterAttestation{}"
    if source.count(empty) != 1:
        parser.error("expected the empty production receipt registry; review before reuse")
    fixture_hashes = {path.name: digest(path.read_bytes()) for path in fixtures}
    fixture_hash = digest(json.dumps(fixture_hashes, sort_keys=True).encode("utf-8"))
    profiles = ("openai_images", "openai_chat_images", "ark_images", "siliconflow_images")
    entries = b",".join(
        b'"' + name.encode("ascii") + b'": {ForkCommit: imageAdapterForkCommit, Evidence: "'
        + fixture_hash.encode("ascii") + b'"}'
        for name in profiles
    )
    entry = b"var imageAdapterReceipts = map[string]ImageAdapterAttestation{" + entries + b"}"
    replacement = source.replace(empty, entry)
    env = dict(os.environ, GOOS="linux", GOARCH="amd64", CGO_ENABLED="0",
               GOFLAGS="", GOWORK="off")
    with tempfile.TemporaryDirectory(prefix="img74-chat-test-", dir=output_dir) as tmp:
        scratch = Path(tmp)
        overlay_source = scratch / "image_adapters.go"
        overlay_source.write_bytes(replacement)
        overlay = scratch / "overlay.json"
        overlay.write_text(json.dumps({"Replace": {str(adapter): str(overlay_source)}}),
                           encoding="utf-8")
        binary = scratch / output.name
        subprocess.run(
            ["go", "test", "-c", "-mod=readonly", "-trimpath", "-overlay",
             str(overlay), "-o", str(binary), "./internal/isolation"],
            cwd=business, env=env, check=True,
        )
        if adapter.read_bytes() != source:
            raise RuntimeError("tracked adapter source changed during the build")
        with binary.open("rb") as src, output.open("xb") as dst:
            shutil.copyfileobj(src, dst)
        print(json.dumps({
            "scope": "synthetic isolation test executable only; NOT a release receipt",
            "fixture_sha256": fixture_hash,
            "fixture_sources_sha256": fixture_hashes,
            "replacement_sha256": digest(replacement),
            "overlay_sha256": digest(overlay.read_bytes()),
            "test_binary_sha256": digest(output.read_bytes()),
        }, indent=2))


if __name__ == "__main__":
    main()
