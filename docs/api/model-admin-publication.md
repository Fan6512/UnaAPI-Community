# 模型发布接口

状态：`backend + Admin BFF/UI implemented locally / verified pending / not deployed`

`services/business-api/cmd/model-catalog enable` 已冻结。所有新模型必须通过本接口的 Admin 四道发布闸门；CLI 仅保留 `validate` 与 `import-candidates`（后者只导入 `candidate`，不会提升为 `enabled`）。

## 发布契约

`POST /api/v1/admin/models` 始终执行发布流程，并在全部硬校验通过后将模型置为 `enabled`，对所有用户公开。接口不再支持 `admit_now` 或人工证据闸门。调用者必须是完成近期 step-up 的 `admin`，并提供变更理由。

请求必须包含：

- 受管 `channel_id` 与非空 `upstream_model`；
- 与计费类型匹配的完整售价和成本；
- `vision`、`function_calling`、`json_mode`、`thinking`、`streaming`、`max_context`、`api_format` 七项能力；
- 有效 `cost_ratio` 及既有目录字段。

服务端使用受管渠道凭据请求该渠道的 `/v1/models`。只有目标 `upstream_model` 出现在返回列表中才允许发布；仅验证渠道可达或密钥有效不算模型级通过。`verification_evidence` 可为空或不完整，只作为发布后巡检元数据。渠道凭据、成本细节和内部上游响应不得返回浏览器。

## 状态语义

- `enabled`：已发布并默认对所有用户开放。
- `candidate`：发布中间态或故障下架态，不是用户侧逐模型审批。
- 发布失败：模型不得进入公开目录，返回稳定校验错误并保留审计。

## 发布后观察

目标规则为无总时限观察：累计 3 条成功网关请求后，复用 reconciliation 的 `StaleAfter`（配置项 `RECONCILE_INGEST_STALE_AFTER`，当前 10 分钟）判断计费日志延迟；累计 3 条正常可计费日志后退出观察。自动回退只允许作用于从未正常计费的观察态新模型；全局 ingest 滞后或单轮多个模型异常时只告警。

该观察与自动回退规则目前尚未实现，不得据本文宣称已上线。在 reconciliation 报表能够可靠按模型归因前，不启动这项实现。

## 失败恢复

当前发布由“写入 candidate”与“提升 enabled”两个数据库事务组成，不是单事务。进程若在两步之间退出，会留下不可见的 candidate；这不是发布成功。

每次发布后必须确认返回值和管理列表中的 `v1_status` 都是 `enabled`。若模型停在 `candidate`，修复导致校验失败的依赖后，使用**完全相同的请求体和同一个 `X-Idempotency-Key`** 重发；服务会复用既有 candidate 并继续提升，不得换键重复创建。重复请求仍未恢复时停止操作并检查审计/服务错误，不得直接改库。
