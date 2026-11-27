> **文档状态（2026-10-31 盘点）**：早期支付实现摘要（historical-reference）；原文完成项对应写作时的实现状态，商户结算、支付回调及当前生产状态必须另验。2026-10-31 为分类日期，不是支付系统验收日期。

# Payment Module Implementation Summary

## 已完成

- 支付宝、微信支付统一使用 GoPay `v1.5.122`，避免旧版本默认跳过 TLS 证书校验的问题。
- Payment 已接入 `cmd/server`、memory/MySQL storage、JWT 用户路由及公开签名回调路由。
- 订单状态拆分为 `pending → paid → credited`，钱包失败时回调重试会继续入账，不会因本地已 paid 永久短路。
- 主动查单确认支付后复用相同结算入口，钱包交易使用稳定幂等号 `payment:<order_no>`。
- 微信回调保留原始请求体与 `Wechatpay-*` 头，使用平台证书验签和 APIv3 Key 解密；支付宝使用 RSA2 公钥/证书验签。
- 订单金额使用整数分，修复 `0.29` 元浮点换算成 28 分的问题。
- 订单取消校验所有权并先调用渠道关单；创建订单先落本地，降低孤儿渠道订单风险。
- 新迁移为 `migrations/0010_payment_orders.sql`，包含渠道流水唯一约束和可空回调字段。

## 配置结论

生产环境在取得真实凭证并启用支付时，固定同时启用：

```text
PAYMENT_ENABLED_METHODS=alipay,wechat
```

商户私钥和证书只从文件读取，不进入仓库。当前没有真实商户凭证，因此代码验证不伪造渠道成功；取得凭证后仍需完成支付宝和微信各自的沙箱/小额实付、二维码、验签回调和查单关单验收。

## 代码验证范围

- Payment 定向单元测试；race 已尝试，但当前 Windows 环境缺少 GCC，需在 Linux/CGO CI 补跑
- Payment vet
- server build
- Business API 全量 test/vet
- Git 差异、敏感信息和构建产物检查
