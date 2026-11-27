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

## 新增文档分类检查（只读）

`python scripts/check-doc-placement.py --staged` 仅检查暂存区新增路径；`--untracked` 检查未跟踪路径；`--base origin/main` 检查相对于指定基线新增的文件。无第三方依赖、只报告错误，不移动文件、删除历史或替代保密检查。参见 [跨 AI 统一路径规则](../docs/catalog/FILE-ROUTING.md)。当前不单独新增昂贵的 CI 任务。
