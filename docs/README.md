# UnaAPI 文档地图

> 状态：`current-navigation` · 整理日期：2026-10-31 · 2026-11-07 新增开发总控台入口并移除手工计数。本文件不是独立生产发布声明。

**统一入口：[文档治理索引](catalog/README.md)**。全量文本清单统一以 [inventory.csv](catalog/inventory.csv) 机器登记为准；历史报告/日记/收据可按时间检索。

## 🚀 新文件（2026-11-07）：开发总控台

> **[docs/PROJECT_CONTROL_CENTER.md](PROJECT_CONTROL_CENTER.md)** — 功能状态一览（12 项功能 + IMG/UI 专项）、生产三层状态（Git 主干 / 容器 Release / 网关）、遗留事项（L-1 至 L-4）、新功能登记授权规则。**AI 助手开发前先读此文件**（已纳入 AGENTS.md 默认必读）。

## 优先阅读（按用途）

1. [**PROJECT_CONTROL_CENTER**](PROJECT_CONTROL_CENTER.md)：**AI 开发前必读**，功能状态与最新证据总览（2026-11-07 新增）。
2. [PROJECT_CONTEXT](../PROJECT_CONTEXT.md)：产品决定、历史运行记录；最新生产事实仍以单项发布证据为准。
3. [AGENTS](../AGENTS.md)、[AI-NATIVE](../AI-NATIVE.md)、`framework.yaml`、`policies/`、`enforcement/`：权限与工程规则。
4. [已采纳 ADR](adr/)、[architecture-v2-domestic](../设计文档/architecture-v2-domestic.md)：架构职责边界。
5. [系统简化 v2.1](../UnaAPI系统简化方案v2.1.md)、[NewAPI 复用矩阵](../NewAPI模块复用矩阵.md)：设计基线；后续 ADR 和新产品决定优先。详见下方"旧规范降级说明"。
6. [接口契约](api/README.md)、[Aegis 工作区](aegis/README.md)：按模块继续阅读。
7. [上线清单](aegis/PRELAUNCH-CHECKLIST.md)及其证据：核对验收时间、适用 SHA、审批范围。

## 旧规范降级说明（2026-11-07）

以下文件仍保留作历史参考，使用前需注意其现役限制：

| 文件 | 现役限制 |
|------|---------|
| `PROJECT_CONTEXT.md` | 包含多阶段"当前"快照（2026-09～11），以各段日期和生产收据判断，不以旧段落的"当前"表述为准。已知冲突见 [KNOWN-CONFLICTS.md](catalog/KNOWN-CONFLICTS.md) P1 项 |
| `PRELAUNCH-CHECKLIST.md` | 原文最后整理日期 2026-10-21，主分支已有 10-27 后变更；不能据此断定所有新工作已验收 |
| `docs/aegis/INDEX.md` | `historical-index` 状态；文件开头保留旧 Batch 段落，当前入口以 `catalog/README.md` 为准 |
| `UnaAPI系统简化方案v2.1.md` | "发布前技术校验"与"发布后默认开放"须区分：发布后的默认行为并不意味着对所有用户立即开放，需结合当前生产实际配置判断 |
| `NewAPI模块复用矩阵.md` | 引用固定 Fork commit 和历史 P0/P1 完成状态，对照现役 Fork manifest 和最新测试方可引用 |
| `docs/aegis/specs/`（早期返利规格） | 若含未执行返利旧规格，以最新已批准版本为准；旧规格保留历史正文，仅供追溯 |

## 历史记录和完整清单

- [正式及散落审查报告（按日期倒序）](catalog/REVIEWS.md) / [正式报告归档](audit/README.md)。
- [开发工作日记、任务交接、验证证据（按日期倒序）](catalog/WORKLOG.md)。
- [历史方案归档、实际合并及保留决策](catalog/ARCHIVE-AND-MERGES.md)。
- [全量机器清单：日期提示、状态、参考价值、审查深度](catalog/inventory.csv)。

历史计划、审查中的 PASS/BLOCKED、旧服务器信息均只代表其日期和审查条件；不得直接用于当前部署/数据清理/支付执行。

## 文档权威顺序

安全与生产门禁始终以 `AGENTS.md`、`AI-NATIVE.md`、`framework.yaml` 与现役策略为准；内容冲突应按以下优先级核验，不得只按文件更新时间覆盖已批准决策：

1. `docs/PROJECT_CONTROL_CENTER.md`：当前功能状态与证据锚点（2026-11-07 新增，AI 必读）。
2. `PROJECT_CONTEXT.md`：当前产品决定、事实入口；生产现状还需结合对应发布收据。
3. 已批准的 `docs/adr/` 与 `设计文档/architecture-v2-domestic.md`：对应架构职责与决策边界。
4. `UnaAPI系统简化方案v2.1.md` 与 `NewAPI模块复用矩阵.md`：设计与复用基线，受更新的已批准决策约束。
5. `docs/aegis/plans/` 和 `docs/aegis/PRELAUNCH-CHECKLIST.md`：计划及验收门槛；必须结合适用 SHA 与最新 checkpoint。
6. `docs/aegis/work/`、`.ai/evidence/`：过程和原始验证，不单独修改现役产品结论。

## 状态词表

- `current`：现役规范或入口，仍应核对范围与时间；`draft`：待审方案；`pending`：待测试、凭据或批准。
- `historical`：旧阶段记录；`archive-candidate`：待核定归档，禁止自动删除。
- 机器清单的 `CANONICAL_*`、`GOVERNANCE`、`*_REVALIDATE`、`HISTORICAL_*` 为结构性分类标签，不是代码或生产验证结论。

## 运行与合规入口

`deploy/`：部署与运维材料；`docs/legal/`：法律文档；`docs/providers/`：渠道与模型准入；`integrations/new-api/`：复用源码、补丁和许可。目录中的历史证据均需核验适用日期，不能直接视为当前操作指令。
