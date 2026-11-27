# API Key 交付 PoC

> **状态：已冻结。** 本目录只用于回归、契约复现和历史故障定位，不是正式发布入口。

正式 API Key 生命周期由 Business API、Worker 以及 `integrations/new-api/manifest.json` 固定的 Una 内部契约共同负责；正式部署入口是 `deploy/business-initial/`。本目录脚本和 Compose 文件不得用于替代版本化发布、绕过 manifest/补丁校验，或承载生产凭据。

保留这些文件是为了复现早期的一次性交付、撤销和内部 token 契约。运行时只能使用隔离测试数据，不得写入真实 API Key、Token、用户数据或生产 `.env`。
