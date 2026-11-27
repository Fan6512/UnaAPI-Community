# 模型 serving 控制接口

状态：Business API 与 Admin BFF 已实现；生产真实 NewAPI/流量验证 pending。

本文是模型临时下架、恢复、未收敛映射重试以及 UI 接入语义的权威接口合同。浏览器只能调用 Admin BFF，不得直接调用 Business API。

## 路由对应

| 用途 | Admin BFF（浏览器） | Business API（服务端） |
| --- | --- | --- |
| 读取模型列表 | `GET /admin/api/models` | `GET /api/v1/admin/models` |
| 切换 serving | `PATCH /admin/api/models/{model}/serving` | `PATCH /api/v1/admin/models/serving?model={model}` |
| 重试未收敛映射 | `POST /admin/api/models/serving/retry` | `POST /api/v1/admin/models/serving/retry` |
| 读取 ingest 水位 | `GET /admin/api/billing/ingest-status` | `GET /api/v1/admin/billing/ingest-status` |

Admin BFF 使用 `una_admin_access` HttpOnly Cookie，并把请求转发到显式 allowlist 中的 Business API 路径。写操作要求完成近期 step-up 的 `admin`。

## 切换 serving

```http
PATCH /admin/api/models/una-text/serving
Content-Type: application/json
X-Idempotency-Key: <16-128 characters>
```

```json
{
  "serving": false,
  "expected_revision": 7,
  "reason": "供应商紧急维护"
}
```

- `serving=false`：新请求应立即被 Business DB 意图拒绝，既有请求及已产生用量继续结算。
- `serving=true`：恢复前会检查所有上游 mapping 的模型连通性；任一检查失败则不恢复。
- `expected_revision` 是模型列表返回的 `revision`。
- 同一业务意图的安全重放使用相同请求体和相同 `X-Idempotency-Key`；不得用新 key 重发旧 revision 来模拟映射重试。

### 成功或收敛中响应

HTTP `200` 表示全部映射已完成；HTTP `202` 表示全部映射仍待 outbox 收敛；HTTP `207` 表示部分完成。

```json
{
  "state": "partially_applied",
  "converging": true,
  "mappings": [
    {
      "mapping_id": "mapping-01",
      "newapi_channel_id": 42,
      "pushed": true
    },
    {
      "mapping_id": "mapping-02",
      "newapi_channel_id": null,
      "pushed": false,
      "error_code": "MIRROR_PENDING"
    }
  ],
  "data": {
    "model": "una-text",
    "serving": false,
    "revision": 8
  }
}
```

`data` 是切换后的权威模型投影。UI 必须用 `data.serving` 和 `data.revision` 更新本地状态，不能继续使用发起请求前的模型对象。

## 重试未收敛映射

```http
POST /admin/api/models/serving/retry
Content-Type: application/json
X-Idempotency-Key: <new request key>
```

```json
{
  "model": "una-text",
  "serving": false,
  "original_idempotency_key": "original-serving-command-key",
  "reason": "重试未生效映射"
}
```

- `serving` 必须等于原命令已落库后的目标状态，应取首次响应的 `data.serving`。
- `original_idempotency_key` 标识原 serving 命令，只选择该 receipt 中未完成的 mapping。
- 本次 HTTP 请求使用新请求 key；重试操作本身不修改 `serving` 或 `revision`。
- 服务端只重新激活原 receipt 的 `pending`、`retry`、`dead_letter` outbox 事件，已完成映射不会重复执行。
- 响应结构和 `200/202/207` 语义与切换接口一致。

## 错误合同

| HTTP | code | UI 行为 |
| --- | --- | --- |
| `400` | `VALIDATION_ERROR` | 保留用户输入，显示字段/操作错误 |
| `401` | 会话错误码 | 进入既有会话刷新或登录流程 |
| `403` | `FORBIDDEN` | 触发 step-up；不要丢失原因和目标状态 |
| `404` | `MODEL_NOT_FOUND` | 刷新列表并关闭当前操作 |
| `409` | `REVISION_CONFLICT` | 使用 `resource_version` 更新冲突提示并刷新模型 |
| `409` | `IDEMPOTENCY_CONFLICT` | 不自动换 key 重试；提示请求内容与 key 不一致 |
| `503` | `PUBLICATION_UNAVAILABLE` / `INTERNAL_ERROR` | 保留操作上下文，允许人工重试 |

CAS 冲突示例：

```json
{
  "code": "REVISION_CONFLICT",
  "message": "模型已被其他管理员更新，请刷新后重试",
  "resource_version": 9
}
```

## 安全与边界

- `reason` 长度为 3–500；BFF schema 当前接受 2 个字符，但 Business API 最终以 3 个字符为准，UI 应按 3 个字符校验。
- 幂等键长度为 16–128。
- `error_code` 是稳定脱敏码，不展示上游原始错误或凭据。
- adapter/keyring 仍只由 outbox worker 持有；浏览器、BFF 和 receipt 不携带渠道凭据。
- `202/207` 是已落库、仍在收敛，不应显示成整体失败。
