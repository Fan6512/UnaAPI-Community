# Admin API 文档索引

浏览器端接口统一经过 `/admin/api/**` Admin BFF；`/api/v1/admin/**` 是 Business API 服务端合同，不应从浏览器直接调用。

| 主题 | 权威文档 | 主要消费者 |
| --- | --- | --- |
| 模型发布 | `docs/api/model-admin-publication.md` | Admin 模型编辑器 |
| serving 下架、恢复、重试、CAS | `docs/api/model-serving-control.md` | Admin 模型列表与收敛提示 |
| ingest 水位 | `docs/api/billing-ingest-status.md` | 改价 SOP、水位卡片 |
| serving UI 交接 | `docs/admin/model-serving-ui-handoff.md` | Admin UI 实现与测试 |
| 微信认证 UI | `docs/api/wechat-auth-ui-contract.md` | Console 登录/绑定 |

历史链接 `docs/api/model-serving-retry.md` 只保留跳转，不再单独维护契约。


## 图片 API 取消与幂等

`POST /v1/images/generations` 固定价图片预约若在提交上游之前被确定性取消且资金已释放，返回 HTTP 409、错误码 `image_request_cancelled`。这是该预约的终态，不是要求客户端自动重试的临时错误。

- 使用原 Idempotency-Key 重放仍返回相同取消结果，不再次提交或扣费。
- 调用者确认取消原因解除且确实需要发起新请求时，才使用新的 Idempotency-Key。
- HOLD、上游已提交或已有结果的请求不适用此自动取消路径，不应通过更换幂等键绕过未知结果。
- 如果钱包来源金额与预约不一致，服务端拒绝自动释放并保留异常供对账及人工核查；不保证异常数据自动解冻。告警与客户端应区分终态取消、未知结果及其他冲突。
