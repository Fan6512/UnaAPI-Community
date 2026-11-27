# UnaAPI OpenResty 网关

本目录只实现独立 Una 网关，不包含或暴露任何上游系统前端、品牌或管理端点。公网候选配置只代理 `/v1/*`；`/api`、`/api/*` 和其他路径直接返回 404。

## 资产分层

| 层级 | 文件 | 定位 |
|---|---|---|
| 本地 PoC | `Dockerfile.poc`、`nginx.conf`、`conf.d/unaapi-gateway.conf`、`docker-compose.poc.yml`、`tests/*` | 隔离验证凭据、缓存损坏、NOSCRIPT 和 Redis 故障；不是生产配置 |
| 共享源码候选 | `lua/*.lua`、`scripts/gate.lua` | PoC 与 production 共用唯一 Lua owner；不得复制第二套鉴权、余额或迁移业务逻辑 |
| 生产源码候选 | `Dockerfile.production`、`nginx.production.conf`、`conf.d/unaapi-gateway.production.conf` | 增加单实例保护、生产日志与固定 upstream failure semantics；仍未部署 |
| Redis HA 候选 | `production/*` | 一主一从、三个 Sentinel、HAProxy master-only 稳定端点的配置模板；单机 Compose 不是主机级 HA |

当前状态只能称为**源码候选**。没有 100/500/1000 并发 P99、切主、故障注入和正式配额证据前，不得称为 production-ready，也不得修改活动 `current`、域名、Nginx、`redis-delivery` 或 `redis-newapi`。

## 共享热路径契约

1. OpenResty 从唯一一个受支持的 Header 读取 Key：`Authorization: Bearer`、`x-api-key` 或 `x-goog-api-key`。多个凭据来源、格式错误或 URL query Key 返回 401；重复 `Authorization` 会由 Nginx 核心在 Lua 前以 400 拒绝，其他重复凭据 Header 由网关以 401 拒绝，均 fail-closed。
2. `resty.openssl.hmac` 在本地计算 current/previous 两版 HMAC-SHA256；raw Key 和 secret 不进入 Redis、日志或错误响应。
3. 正常路径只执行一次预加载 `EVALSHA`。脚本在同一次调用内检查全局 ready/epoch、API Key lookup JSON、用户状态 Hash 和钱包 Hash。
4. ready key 缺失、类型错误、值损坏，或 epoch 缺失、非字符串、非正整数时返回 503。缓存发布者必须在全量重建前移除 ready，在全部派生缓存完成后再发布新的正整数 epoch 和 ready marker，避免把空 Redis 误判成大量 401。
5. missing/revoked Key → 401；用户非 active → 403；`balance <= 0.0000` → 402；Redis 断连/超时、缓存缺失/损坏、ready/epoch 无效、NOSCRIPT 恢复失败 → 503。
6. 钱包金额按固定四位十进制字符串判断，不转 Lua number。`provisioning_status` 被缓存并校验完整性，但 V1 网关不把它作为额外放行条件。
7. previous HMAC 命中时，脚本只向 `una:hmac_migrations` 写幂等迁移请求，不创建 current lookup。Business Worker 仍是 MySQL 更新和新 Redis 映射的唯一 owner。
8. NOSCRIPT 只在返回错误的同一 Redis 连接上执行一次 `SCRIPT LOAD`，随后只重试一次 `EVALSHA`；失败继续 503，不换连接循环重试。

默认 ready 合同：

| 变量 | 默认值 | 要求 |
|---|---|---|
| `REDIS_GATEWAY_READY_KEY` | `una:gateway_cache:ready` | string，值必须等于 ready value |
| `REDIS_GATEWAY_EPOCH_KEY` | `una:gateway_cache:epoch` | string，内容必须是正整数 |
| `REDIS_GATEWAY_READY_VALUE` | `ready` | 1-64 字节、无空白 |

## 单实例保护

`gateway_limits.lua` 使用 `lua_shared_dict una_gateway_limits`，只保护**当前 OpenResty 实例**：

- 每 IP 固定窗口速率；
- 每 API Key HMAC 指纹固定窗口速率；
- 单实例全局并发；
- 单实例每 Key 并发；
- log phase 通过 `gateway_limits_release.lua` 释放已获取的并发计数。

超限固定返回 `429` 并携带 `Retry-After`。shared dict 或保护参数损坏时 fail-closed 为 503。该实现不提供跨多个 OpenResty 实例的全局限流，也未引入 Redis Cluster 或动态套餐控制面。

| 变量 | 保守默认值 | 含义 |
|---|---:|---|
| `UNA_GATEWAY_IP_RATE_LIMIT` | 60 | 每 IP 每窗口请求数 |
| `UNA_GATEWAY_IP_RATE_WINDOW_SECONDS` | 60 | IP 窗口秒数 |
| `UNA_GATEWAY_KEY_RATE_LIMIT` | 120 | 每 Key 每窗口请求数 |
| `UNA_GATEWAY_KEY_RATE_WINDOW_SECONDS` | 60 | Key 窗口秒数 |
| `UNA_GATEWAY_GLOBAL_CONCURRENCY_LIMIT` | 64 | 单实例全局在途请求 |
| `UNA_GATEWAY_KEY_CONCURRENCY_LIMIT` | 8 | 单 Key 在途请求 |
| `UNA_GATEWAY_CONCURRENCY_RETRY_AFTER_SECONDS` | 1 | 并发超限 Retry-After |

**这些默认值只是保守启动候选，生产必须通过 100/500/1000 并发压测按成功率、P50/P95/P99、Redis 时延、429/503 比例和流式请求时长校准。未经压测不得直接采用。**

## Redis 与上游故障语义

- Redis 连接目标由 `UNA_REDIS_HOST`/`UNA_REDIS_PORT` 指定；production 固定连接 HAProxy 服务名 `haproxy:6379`，不直连某个 Redis 节点。
- Redis 密码优先使用且 production 强制使用 `UNA_REDIS_PASSWORD_FILE`；password file 与 `UNA_REDIS_PASSWORD` 同时配置会返回 503。
- `UNA_REDIS_CONNECT_TIMEOUT_MS`、`UNA_REDIS_SEND_TIMEOUT_MS`、`UNA_REDIS_READ_TIMEOUT_MS` 分别控制 connect/send/read，互不复用。
- Redis、缓存和 ready/epoch 故障 → 503；余额不足 → 402；保护超限 → 429 + `Retry-After`。
- 上游连接失败由 Nginx 返回 502；上游超时返回 504。
- `proxy_next_upstream off` 且 `proxy_next_upstream_tries 1`，不自动重试非幂等请求；上游正常返回的业务状态保持透传。

## PoC 可复现运行

需要 Docker Desktop/Compose。这里的 secret 仅用于隔离本地 PoC，不得用于其他环境：

Windows PowerShell：

```powershell
cd E:\UnaAPI\deploy\openresty
powershell -ExecutionPolicy Bypass -File .\tests\poc.ps1
```

Linux / 隔离服务器：

```bash
cd /path/to/UnaAPI/deploy/openresty
bash ./tests/poc.sh
```

Linux 脚本默认使用独立 Compose project，并在退出时执行 `down -v --remove-orphans`；仅在故障排查需要保留容器时设置 `KEEP_POC=1`。PoC 只绑定本机 `18080`，不得开放防火墙或接入现有站点 Nginx。

OpenResty 基础镜像已自带 `resty.redis`。PoC 和 production 镜像只额外安装 LuaRocks 官方发布的 `lua-resty-openssl 1.8.0-1` source rock，并校验固定 SHA-256 `68c3359e6aa1706a57007e1da4ba61290374742862952ef3f622ef9bbac70eaf`。

PoC 脚本仍只代表隔离功能证据。未来运行门、HA 限制和 Secret 准备见 `production/README.md`。
