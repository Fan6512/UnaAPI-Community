#!/usr/bin/env python3
import json, sys
from pathlib import Path
sys.path.insert(0, str(Path(__file__).parent))
from ane import classify, validate_route, detect

def check(ok, message):
    if not ok: raise AssertionError(message)

def main():
    root = Path(__file__).resolve().parents[1]
    for p in [root / "framework.yaml", root / "AI-NATIVE.md", root / "runtime/router/route.schema.json"]:
        check(p.exists(), f"missing {p}")
    check(classify("fix login button")["risk"] == "R2", "login risk floor")
    c = classify("implement payment refund"); check((c["complexity"], c["risk"]) == ("C3", "R3"), "payment floors")
    check(classify("DROP TABLE users")["risk"] == "R4", "destructive risk floor")
    check(validate_route({"route":{"mode":"DIRECT","workflow":[],"approvals":[],"reasons":[]}}) == [], "route validation")
    print("AI Native Engineering v2.1 self-test: PASS")

if __name__ == "__main__": main()
