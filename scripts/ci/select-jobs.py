"""Select existing CI jobs from changed paths. --self-test never starts runners."""
import json
import os
from pathlib import Path
import subprocess
import sys

JOBS = ("docs", "maintenance", "b0", "frontend", "business", "observability", "g2", "g3")


def select(paths, scope=None, available=None):
    paths = list(paths)
    selected = {"docs"}
    if scope:
        if scope in ("g2", "g3") and available is not None and scope not in available:
            raise ValueError(f"Explicit scope {scope} unavailable in this checkout")
        chosen = set(JOBS) if scope == "all" else ({"docs", "business", "g3"} if scope == "g3" else {"docs", scope})
        return chosen - ({"g2", "g3"} - available) if available is not None else chosen
    for path in paths:
        if path.startswith(("docs/", ".ai/evidence/")):
            continue
        if path in (".github/workflows/ci.yml", "scripts/ci/select-jobs.py"):
            selected.update(JOBS)
        elif path.startswith(("apps/", "packages/")) or path in ("package.json", "pnpm-lock.yaml", "pnpm-workspace.yaml", "tsconfig.json"):
            selected.add("frontend")
        elif path.startswith("services/business-api/"):
            selected.add("business")
            if "canvas" in path or "/apikey/" in path:
                selected.add("g3")
        elif path.startswith(("deploy/canvas-infrastructure/",)):
            selected.add("g2")
        elif path.startswith("integrations/canvas/"):
            selected.add("g3")
        elif path.startswith(("scripts/create-center-b0/",)):
            selected.add("b0")
        elif path.startswith(("deploy/business-initial/", "deploy/operations/maintenance/")):
            selected.add("maintenance")
        elif path.startswith(("deploy/monitoring/", "scripts/ci/verify-observability")):
            selected.add("observability")
        elif path.startswith("scripts/tests/test_doc_") or path in ("scripts/check-doc-placement.py", "scripts/build-doc-inventory.py"):
            continue
        else:
            # Unknown owners retain general coverage without expensive unrelated Canvas jobs.
            selected.update(set(JOBS) - {"g2", "g3"})
    if available is not None:
        for key, prefix in (("g2", "deploy/canvas-infrastructure/"), ("g3", "integrations/canvas/")):
            # A touched/deleted component must execute and expose its missing entrypoint.
            if key not in available and not any(path.startswith(prefix) for path in paths):
                selected.discard(key)
                print(f"{key}: NOT_RUN, source is not in this checkout")
    return selected


def self_test():
    assert select(["docs/a.md", ".ai/evidence/result.json"]) == {"docs"}
    assert select(["apps/console/app/page.tsx"]) == {"docs", "frontend"}
    assert select(["services/business-api/internal/wallet/service.go"]) == {"docs", "business"}
    assert select(["deploy/canvas-infrastructure/compose.json"]) == {"docs", "g2"}
    assert select(["integrations/canvas/g3-identity.patch"]) == {"docs", "g3"}
    assert select([".github/workflows/ci.yml"]) == set(JOBS)
    assert select([], "all") == set(JOBS)
    assert select([], "g2") == {"docs", "g2"}
    assert select([], "docs") == {"docs"}
    assert "g2" not in select([".github/workflows/ci.yml"], available=set())
    assert "g2" in select(["deploy/canvas-infrastructure/run-integration.sh"], available=set())
    assert "g3" in select(["integrations/canvas/manifest.json"], available=set())
    for path in (".editorconfig", ".github/ISSUE_TEMPLATE/bug.yml"):
        unknown = select([path], available={"g2", "g3"})
        assert unknown == set(JOBS) - {"g2", "g3"}
    assert select(["scripts/ci/select-jobs.py"], available={"g2", "g3"}) == set(JOBS)
    assert select([], "all", available=set()) == set(JOBS) - {"g2", "g3"}
    for scope in ("g2", "g3"):
        try:
            select([], scope, available=set())
        except ValueError:
            pass
        else:
            raise AssertionError("explicit missing scope must fail")
    assert "frontend" in select(["apps/site/content.md"])
    assert "business" in select(["services/business-api/fixture.txt"])
    workflow = Path(".github/workflows/ci.yml").read_text(encoding="utf8")
    for name in ("canvas-g2-infrastructure", "canvas-g3-identity"):
        assert workflow.count("  " + name + ":\n") == 1
    assert "ready_for_review" in workflow and "pull_request.draft == false" in workflow
    assert "workflow_dispatch:" in workflow
    print("selector/workflow assertions PASS")


def main():
    if sys.argv[1:] == ["--self-test"]:
        self_test()
        return
    event = json.loads(Path(os.environ["GITHUB_EVENT_PATH"]).read_text(encoding="utf8"))
    name = os.environ["GITHUB_EVENT_NAME"]
    available = {key for key, source in (("g2", "deploy/canvas-infrastructure/run-integration.sh"), ("g3", "integrations/canvas/manifest.json")) if Path(source).is_file()}
    if name == "workflow_dispatch":
        jobs = select([], event.get("inputs", {}).get("scope", "all"), available)
    else:
        if name == "pull_request":
            if event["pull_request"]["draft"]:
                jobs = set()
                with open(os.environ["GITHUB_OUTPUT"], "a") as output:
                    output.writelines(f"{key}=false\n" for key in JOBS)
                return
            base, head = event["pull_request"]["base"]["sha"], event["pull_request"]["head"]["sha"]
            revision = base + "..." + head
        else:
            base, head = event["before"], event["after"]
            revision = base + ".." + head
        if os.environ.get("CI_SELECTOR_BOOTSTRAP") == "1":
            print("::warning::Base selector absent; conservative available full selection; maintainer review required")
            jobs = select([], "all", available)
        elif set(base) == {"0"}:
            jobs = select([], "all", available)
        else:
            try:
                raw = subprocess.check_output(["git", "diff", "--name-only", "--no-renames", "-z", revision])
            except subprocess.CalledProcessError:
                print("::warning::git diff failed; conservative available full selection; maintainer review required")
                jobs = select([], "all", available)
            else:
                paths = [path for path in raw.decode("utf8").split("\0") if path]
                if any(path in (".github/workflows/ci.yml", "scripts/ci/select-jobs.py") for path in paths):
                    print("::warning::Workflow/selector changes require independent maintainer approval before merge")
                jobs = select(paths, available=available)
    with open(os.environ["GITHUB_OUTPUT"], "a") as output:
        output.writelines(f"{key}={str(key in jobs).lower()}\n" for key in JOBS)


if __name__ == "__main__":
    main()
