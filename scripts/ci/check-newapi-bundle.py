#!/usr/bin/env python3
"""Normalize, sanitize and verify the embedded NewAPI source bundle."""
from __future__ import annotations
import argparse
import hashlib
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
PUBLIC_AUTHOR = "Fan6512"
PUBLIC_EMAIL = "87934453+Fan6512@users.noreply.github.com"
PUBLIC_MESSAGE = "Community fork source snapshot"
PUBLIC_REF = "refs/heads/community-fork-source"

def fail(message: str) -> None:
    raise SystemExit("NESTED_BUNDLE_FAIL: " + message)

def run(args: list[str], cwd: Path | None = None) -> str:
    try:
        result = subprocess.run(args, cwd=cwd, check=True, stdout=subprocess.PIPE,
                               stderr=subprocess.PIPE, text=True)
    except subprocess.CalledProcessError:
        fail("a Git verification command failed")
    return result.stdout.strip()

def replace_once(root: Path, relative: str, old: str, new: str, expected_count: int = 1) -> None:
    path = root / relative
    if not path.is_file():
        fail("an expected source fixture is missing: " + relative)
    content = path.read_text(encoding="utf-8")
    old_count = content.count(old)
    new_count = content.count(new)
    if old_count == expected_count:
        content = content.replace(old, new)
        path.write_text(content, encoding="utf-8")
        return
    if old_count == 0 and new_count == expected_count:
        return
    fail("an expected source fixture count changed: " + relative)

def sanitize_source_tree(source: Path) -> None:
    machine_token = '"' + ("0123456789abcdef" * 2) + '"'
    replace_once(source, "controller/una_internal_token_test.go",
                 'machineToken := ' + machine_token,
                 'machineToken := strings.Repeat("x", 32)')
    replace_once(source, "controller/una_internal_gateway_test.go",
                 'machineToken := ' + machine_token,
                 'machineToken := strings.Repeat("x", 32)')
    replace_once(source, "middleware/una_internal_auth_test.go",
                 'import (\n\t"net/http"\n',
                 'import (\n\t"net/http"\n\t"strings"\n')
    replace_once(source, "middleware/una_internal_auth_test.go",
                 'const secret = ' + machine_token,
                 'const secret = strings.Repeat("x", 32)')

    token_fixtures = {
        '"abcd1234efgh5678"': '"list-token-fixture"',
        '"ijkl1234mnop5678"': '"search-token-fixture"',
        '"qrst1234uvwx5678"': '"detail-token-fixture"',
        '"yzab1234cdef5678"': '"edit-token-fixture"',
    }
    for old, new in token_fixtures.items():
        replace_once(source, "controller/token_test.go", old, new)

    begin_strip = '"-----BEGIN PRIVATE' + ' KEY-----"'
    begin_decode = '"-----BEGIN PRIVATE' + ' KEY-----\\n"'
    end_strip = '"-----END PRIVATE' + ' KEY-----"'
    end_decode = '"\\n-----END PRIVATE' + ' KEY-----"'
    replace_once(source, "relay/channel/vertex/service_account.go",
                 begin_strip, '"-----BEGIN PRIVATE" + " KEY-----"')
    replace_once(source, "relay/channel/vertex/service_account.go",
                 begin_decode, '"-----BEGIN PRIVATE" + " KEY-----\\n"')
    replace_once(source, "relay/channel/vertex/service_account.go",
                 end_strip, '"-----END PRIVATE" + " KEY-----"')
    replace_once(source, "relay/channel/vertex/service_account.go",
                 end_decode, '"\\n-----END PRIVATE" + " KEY-----"')

    for relative in (
        "relaykit/relayconvert/kitutil/mask.go",
        "relaykit/relayconvert/kitutil/mask_test.go",
    ):
        path = source / relative
        if not path.is_file():
            fail("an expected source fixture is missing: " + relative)
        content = path.read_text(encoding="utf-8")
        matches = re.findall(r"AIzaSy[A-Za-z0-9_-]{33}", content)
        if len(matches) == 1:
            path.write_text(content.replace(matches[0], "fake-key-for-mask-test", 1),
                            encoding="utf-8")
        elif len(matches) == 0 and content.count("fake-key-for-mask-test") == 1:
            pass
        else:
            fail("Google key fixture count changed: " + relative)
    replace_once(source, "service/una_billing_logs_test.go",
                 '"20261024123456789012345abcdefghijklmnop"',
                 '"test-request-id"', expected_count=3)

def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--prepare-to", required=True)
    parser.add_argument("--extract-to", required=True)
    args = parser.parse_args()

    manifest_path = ROOT / "integrations/new-api/manifest.json"
    manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
    artifacts = manifest.get("artifacts", [])
    if len(artifacts) != 1 or artifacts[0].get("format") != "git-bundle":
        fail("manifest must identify exactly one Git bundle")
    bundle = (manifest_path.parent / "artifacts" / artifacts[0]["file"]).resolve()
    if not bundle.is_file():
        fail("manifest bundle is missing")
    if hashlib.sha256(bundle.read_bytes()).hexdigest() != artifacts[0].get("sha256"):
        fail("bundle SHA-256 does not match the manifest")

    upstream = manifest["upstream"]
    fork = manifest["fork"]
    expected_ref = f'{fork["commit"]} {PUBLIC_REF}'
    heads = run(["git", "bundle", "list-heads", str(bundle)])
    if heads.splitlines() != [expected_ref]:
        fail("bundle refs do not match the approved public ref")

    prepare_to = Path(args.prepare_to).resolve()
    if prepare_to.exists():
        shutil.rmtree(prepare_to)
    output_artifacts = prepare_to / "integrations" / "new-api" / "artifacts"
    output_artifacts.mkdir(parents=True)
    output_bundle = output_artifacts / artifacts[0]["file"]

    extract_to = Path(args.extract_to).resolve()
    if extract_to.exists():
        shutil.rmtree(extract_to)
    extract_to.mkdir(parents=True)

    with tempfile.TemporaryDirectory(prefix="unaapi-bundle-audit-") as temp:
        repo = Path(temp) / "upstream"
        repo.mkdir()
        run(["git", "init", "--quiet", str(repo)])
        run(["git", "-C", str(repo), "remote", "add", "origin", upstream["repository"]])
        run(["git", "-C", str(repo), "fetch", "--quiet", "--no-tags", "--depth=1",
             "origin", upstream["commit"]])
        run(["git", "-C", str(repo), "bundle", "verify", str(bundle)])
        run(["git", "-C", str(repo), "fetch", "--quiet", "--no-tags",
             str(bundle), PUBLIC_REF])
        original = run(["git", "-C", str(repo), "rev-parse", "FETCH_HEAD"])
        original_tree = run(["git", "-C", str(repo), "rev-parse", "FETCH_HEAD^{tree}"])
        if original != fork["commit"] or original_tree != fork["tree"]:
            fail("original fork commit or tree identity does not match")
        run(["git", "-C", str(repo), "merge-base", "--is-ancestor",
             upstream["commit"], original])

        archive = subprocess.run(["git", "-C", str(repo), "archive", original],
                                 check=True, stdout=subprocess.PIPE,
                                 stderr=subprocess.PIPE).stdout
        subprocess.run(["tar", "-xf", "-", "-C", str(extract_to)],
                       input=archive, check=True, stdout=subprocess.DEVNULL,
                       stderr=subprocess.PIPE)
        sanitize_source_tree(extract_to)

        index_file = Path(temp) / "source.index"
        index_env = dict(os.environ)
        index_env.update({
            "GIT_DIR": str(repo / ".git"),
            "GIT_WORK_TREE": str(extract_to),
            "GIT_INDEX_FILE": str(index_file),
        })
        try:
            subprocess.run(["git", "read-tree", original_tree], env=index_env,
                           check=True, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
            subprocess.run(["git", "add", "-A"], cwd=extract_to, env=index_env,
                           check=True, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
            new_tree = subprocess.run(["git", "write-tree"], env=index_env,
                                      check=True, stdout=subprocess.PIPE,
                                      stderr=subprocess.PIPE, text=True).stdout.strip()
        except subprocess.CalledProcessError:
            fail("sanitized source tree could not be written")

        dates = run(["git", "-C", str(repo), "show", "-s",
                     "--format=%aI%x00%cI", original]).split("\x00")
        if len(dates) != 2:
            fail("fork commit dates could not be parsed")
        env = dict(os.environ)
        env.update({
            "GIT_AUTHOR_NAME": PUBLIC_AUTHOR,
            "GIT_AUTHOR_EMAIL": PUBLIC_EMAIL,
            "GIT_AUTHOR_DATE": dates[0],
            "GIT_COMMITTER_NAME": PUBLIC_AUTHOR,
            "GIT_COMMITTER_EMAIL": PUBLIC_EMAIL,
            "GIT_COMMITTER_DATE": dates[1],
        })
        try:
            result = subprocess.run(
                ["git", "-C", str(repo), "commit-tree", new_tree,
                 "-p", upstream["commit"]],
                input=(PUBLIC_MESSAGE + "\n").encode("utf-8"),
                env=env, check=True, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        except subprocess.CalledProcessError:
            fail("public fork snapshot commit could not be created")
        normalized_commit = result.stdout.decode("ascii").strip()
        run(["git", "-C", str(repo), "update-ref", PUBLIC_REF, normalized_commit])
        run(["git", "-C", str(repo), "bundle", "create", str(output_bundle),
             PUBLIC_REF, "^" + upstream["commit"]])

        normalized_manifest = json.loads(json.dumps(manifest))
        normalized_manifest["fork"]["commit"] = normalized_commit
        normalized_manifest["fork"]["tree"] = new_tree
        normalized_manifest["artifacts"][0]["sha256"] = hashlib.sha256(
            output_bundle.read_bytes()).hexdigest()
        (prepare_to / "integrations" / "new-api" / "manifest.json").write_text(
            json.dumps(normalized_manifest, indent=2) + "\n", encoding="utf-8")

        run(["git", "-C", str(repo), "bundle", "verify", str(output_bundle)])
        normalized_heads = run(["git", "-C", str(repo), "bundle", "list-heads",
                                str(output_bundle)])
        if normalized_heads.splitlines() != [f"{normalized_commit} {PUBLIC_REF}"]:
            fail("normalized bundle contains unexpected refs")
        run(["git", "-C", str(repo), "fetch", "--quiet", "--no-tags",
             str(output_bundle), PUBLIC_REF])
        fetched = run(["git", "-C", str(repo), "rev-parse", "FETCH_HEAD"])
        tree = run(["git", "-C", str(repo), "rev-parse", "FETCH_HEAD^{tree}"])
        if fetched != normalized_commit or tree != new_tree:
            fail("normalized commit/tree identity does not match")
        run(["git", "-C", str(repo), "merge-base", "--is-ancestor",
             upstream["commit"], fetched])
        run(["git", "-C", str(repo), "fsck", "--full", "--no-reflogs"])

        metadata = run(["git", "-C", str(repo), "show", "-s",
                        "--format=%an%x00%ae%x00%cn%x00%ce%x00%B", fetched])
        fields = metadata.split("\x00", 4)
        if len(fields) != 5 or fields[0] != PUBLIC_AUTHOR or fields[2] != PUBLIC_AUTHOR:
            fail("normalized author/committer identity is not public")
        if fields[1] != PUBLIC_EMAIL or fields[3] != PUBLIC_EMAIL or fields[4] != PUBLIC_MESSAGE:
            fail("normalized commit metadata did not match the public identity")

    print("NESTED_BUNDLE_PASS: sanitized source, public identity, checksum, refs, ancestry, tree, fsck")
    return 0

if __name__ == "__main__":
    raise SystemExit(main())
