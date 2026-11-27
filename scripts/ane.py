#!/usr/bin/env python3
"""Small, dependency-free executable foundation for AI Native Engineering v2.1."""
from __future__ import annotations
import json, os, re, subprocess, sys
from datetime import datetime, timezone
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
LEVELS = {"C0": 0, "C1": 1, "C2": 2, "C3": 3, "C4": 4, "R0": 0, "R1": 1, "R2": 2, "R3": 3, "R4": 4}

def load_yaml(path=ROOT / "framework.yaml"):
    # Keep runtime dependency-free; the signal table is mirrored here and validated by self-test.
    return path.read_text(encoding="utf-8")

SIGNALS = {
    "authentication": (["auth", "login", "password", "jwt", "session", "permission", "oauth"], "R2", "C1"),
    "user_data": (["pii", "personal data", "email", "profile", "user data"], "R2", "C1"),
    "payment": (["payment", "billing", "refund", "charge", "invoice", "money"], "R3", "C3"),
    "production": (["production", "deploy", "release", "migration"], "R3", "C2"),
    "destructive": (["drop table", "delete all", "destroy", "reset database", "force push"], "R4", "C2"),
}

def max_level(a, b, prefix):
    return f"{prefix}{max(LEVELS[a], LEVELS[b])}"

def classify(request, complexity="C0", risk="R0", diff="", metadata="", override=None):
    text = f"{request}\n{diff}\n{metadata}".lower()
    found = []
    for name, (patterns, min_risk, min_complexity) in SIGNALS.items():
        hits = [p for p in patterns if p in text]
        if hits:
            found.append({"name": name, "matches": hits, "minimum_risk": min_risk, "minimum_complexity": min_complexity})
            risk = max_level(risk, min_risk, "R")
            complexity = max_level(complexity, min_complexity, "C")
    mode = "DIRECT" if LEVELS[complexity] <= 0 and LEVELS[risk] <= 0 else "LITE" if LEVELS[complexity] <= 2 and LEVELS[risk] <= 1 else "FULL" if LEVELS[complexity] <= 3 and LEVELS[risk] <= 2 else "COLLAB"
    approvals = []
    if risk == "R4": approvals.append("critical")
    if any(s["name"] == "production" for s in found): approvals.append("production")
    if any(s["name"] == "destructive" for s in found): approvals.append("destructive")
    result = {"complexity": complexity, "risk": risk, "mode": mode, "signals": found, "approvals": sorted(set(approvals))}
    if override:
        before = {"complexity": complexity, "risk": risk}
        if override.get("complexity") in LEVELS and override["complexity"].startswith("C"): result["complexity"] = override["complexity"]
        if override.get("risk") in LEVELS and override["risk"].startswith("R"): result["risk"] = override["risk"]
        result["mode"] = "DIRECT" if LEVELS[result["complexity"]] <= 0 and LEVELS[result["risk"]] <= 0 else "LITE" if LEVELS[result["complexity"]] <= 2 and LEVELS[result["risk"]] <= 1 else "FULL" if LEVELS[result["complexity"]] <= 3 and LEVELS[result["risk"]] <= 2 else "COLLAB"
        result["approvals"] = sorted(set((["critical"] if result["risk"] == "R4" else []) + (["production"] if any(s["name"] == "production" for s in found) else []) + (["destructive"] if any(s["name"] == "destructive" for s in found) else [])))
        result["override_reason"] = override.get("reason", "manual")
        result["override_from"] = before
    return result

def detect(root=Path.cwd(), verify=False):
    candidates = [("node", "package.json", "npm test"), ("python", "pyproject.toml", "python -m pytest"), ("python", "pytest.ini", "python -m pytest"), ("go", "go.mod", "go test ./..."), ("rust", "Cargo.toml", "cargo test"), ("java", "pom.xml", "mvn test"), ("make", "Makefile", "make test")]
    result = {"providers": [], "test_command": None}
    for provider, marker, command in candidates:
        if (root / marker).exists():
            result["providers"].append(provider)
            result["test_command"] = result["test_command"] or command
    result["security_scanner"] = "gitleaks" if (root / ".gitleaks.toml").exists() else None
    result["test_command_verified"] = False
    if verify and result["test_command"]:
        try:
            completed = subprocess.run(result["test_command"], shell=True, cwd=root, capture_output=True, timeout=5)
            result["test_command_verified"] = completed.returncode == 0
        except (OSError, subprocess.TimeoutExpired):
            pass
    return result

def task_path(task_id):
    if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._-]{0,63}", task_id): raise ValueError("invalid task id")
    return ROOT / ".ai" / "tasks" / task_id / "task.yaml"

def read_task(task_id):
    path = task_path(task_id)
    if not path.exists(): raise FileNotFoundError(path)
    return path.read_text(encoding="utf-8")

def update_task(task_id, field, value):
    path = task_path(task_id); path.parent.mkdir(parents=True, exist_ok=True)
    content = path.read_text(encoding="utf-8") if path.exists() else f"id: {task_id}\n"
    lines = content.splitlines()
    key = field.split(".")[-1]
    scalar = json.dumps(value, ensure_ascii=False) if isinstance(value, (dict, list)) else str(value)
    for i, line in enumerate(lines):
        if re.match(rf"^\s*{re.escape(key)}:\s*", line):
            indent = line[:len(line)-len(line.lstrip())]; lines[i] = f"{indent}{key}: {scalar}"; break
    else: lines.append(f"{key}: {scalar}")
    path.write_text("\n".join(lines) + "\n", encoding="utf-8")
    return path

def validate_route(data):
    if not isinstance(data, dict) or not isinstance(data.get("route"), dict): return ["missing route object"]
    route = data["route"]
    errors = [f"missing route.{k}" for k in ("mode", "workflow", "approvals", "reasons") if k not in route]
    if route.get("mode") not in ("DIRECT", "LITE", "FULL", "COLLAB"): errors.append("invalid route.mode")
    for k in ("workflow", "approvals", "reasons"):
        if k in route and not isinstance(route[k], list): errors.append(f"route.{k} must be an array")
    return errors

def main(argv):
    if len(argv) < 2: print("usage: ane.py classify|detect|validate|task-state|task-read|task-update"); return 2
    cmd = argv[1]
    if cmd == "classify":
        args = list(argv[2:]); override = None
        if "--override-risk" in args:
            i = args.index("--override-risk"); override = {"risk": args[i+1], "reason": args[i+2] if i+2 < len(args) else "manual"}; args[i:i+3] = []
        print(json.dumps(classify(" ".join(args), override=override), ensure_ascii=False, indent=2)); return 0
    if cmd == "detect": print(json.dumps(detect(verify="--verify" in argv), indent=2)); return 0
    if cmd == "validate":
        try: data = json.loads(Path(argv[2]).read_text(encoding="utf-8"))
        except Exception as e: print(str(e)); return 1
        errors = validate_route(data); print(json.dumps({"valid": not errors, "errors": errors}, indent=2)); return int(bool(errors))
    if cmd == "task-state":
        task_id = argv[2] if len(argv) > 2 else "task"
        path = task_path(task_id); path.parent.mkdir(parents=True, exist_ok=True)
        if not path.exists(): path.write_text(f"id: {task_id}\nstate:\n  current: intent\nclassification:\n  complexity: C0\n  risk: R0\n  mode: DIRECT\n", encoding="utf-8")
        print(path); return 0
    if cmd == "task-read": print(read_task(argv[2])); return 0
    if cmd == "task-update":
        if len(argv) < 5: print("usage: ane.py task-update TASK FIELD VALUE"); return 2
        print(update_task(argv[2], argv[3], argv[4])); return 0
    return 2

if __name__ == "__main__": raise SystemExit(main(sys.argv))
