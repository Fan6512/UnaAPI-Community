#!/usr/bin/env python3
from pathlib import Path
import shutil

ROOT = Path(__file__).resolve().parents[1]
def main():
    project = Path.cwd()
    target = project / ".ai"
    for name in ["intents", "specs", "plans", "reviews", "verifications", "evidence", "tasks"]:
        (target / name).mkdir(parents=True, exist_ok=True)
    marker = project / ".ai" / "README.md"
    marker.write_text("# AI Native task workspace\n\nTask state lives under `tasks/<task-id>/task.yaml`.\n", encoding="utf-8")
    print("AI Native Engineering v2.1 initialized (.ai workspace ready)")

if __name__ == "__main__": main()
