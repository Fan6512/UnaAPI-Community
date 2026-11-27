# Executable foundation

These dependency-free scripts are the V2.1 execution surface:

```text
python scripts/init.py                 # initialize a project task workspace
python scripts/ane.py classify "..."   # resolve C/R floors and approvals
python scripts/ane.py detect            # discover safe test providers
python scripts/ane.py validate route.json
python scripts/ane.py task-state TASK   # create shared cross-agent state
python scripts/ane.py task-read TASK
python scripts/ane.py task-update TASK state.current verification
python scripts/self-test.py
```

POSIX wrappers with the same names (`self-test.sh`, `init.sh`, `classify.sh`, `detect.sh`, `validate.sh`, `task-state.sh`) are provided for CI and shell users. On Windows, invoke the bundled/project Python executable explicitly.

Add `--verify` to `detect` only when you explicitly want the discovered test command run with a five-second timeout. Detection never runs deployment, migration, reset, delete, or other destructive commands. Local hooks are convenience checks; protected CI/deployment gates remain authoritative.
