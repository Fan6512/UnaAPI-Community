> 历史骨架说明：本文的阶段描述保留用于追溯；当前发行与开发入口以 [PROJECT_CONTEXT.md](PROJECT_CONTEXT.md) 和 [PRELAUNCH-CHECKLIST](docs/aegis/PRELAUNCH-CHECKLIST.md) 为准。以下本地命令不构成生产迁移或运行授权。

# UnaAPI 控制台与 Business API 骨架

本目录是审计边界确定后的第一阶段实现，不包含 new-api 或 sub2api 源码。

## 目录

- `apps/console`：Una 品牌 Next.js 登录、注册和控制台。
- `services/business-api`：Go/Gin 认证 API、`AuthProvider` 基础实现和 `NewAPIAdapter` 边界。
- `services/business-api/migrations`：MySQL 8+ 认证与 outbox 初始表。

## 当前可用范围

- 邮箱注册、邮箱验证码、邮箱验证、密码登录、一次性密码重置、access/refresh token、刷新令牌轮换与复用检测、登出、`/me`。
- 注册后用户状态为 `token_pending`，并写入 NewAPI Token provision outbox 事件。
- 控制台 BFF 使用 HttpOnly Cookie，不把 refresh token 暴露给浏览器 JavaScript。
- 登录/注册/控制台响应式页面，支持 320px 以上移动端。

## 当前开发限制

Business API 支持两种显式模式：`AUTH_STORE=memory` 只用于短期本地 UI/API 契约调试，重启会清空数据，API Key secret delivery 保持 fail-closed；`AUTH_STORE=mysql-redis` 使用 MySQL 用户仓库、Redis Session 仓库和独立 Redis API Key delivery store。生产环境会拒绝内存模式。MySQL 注册事务会同时写入用户和 outbox，并由仓库强制使用 UTC 驱动转换与 MySQL session 时区；Redis 使用 Lua 原子完成 refresh token 轮换、旧令牌复用检测和 family 撤销，同时拒绝轮换中的用户身份、token version 变更和新 token hash 冲突。邮箱验证码只保存 HMAC-SHA256，密码重置令牌只保存 SHA-256；两类挑战均有 TTL、发送冷却和一次性消费语义。`internal/newapi.DisabledAdapter` 仍是未配置/测试实现，不作为运行时 fallback；Business API server 不注入 NewAPI mutation adapter。

## 本地启动

1. 复制 `services/business-api/.env.example` 为本地 `.env`，分别生成至少 32 字节随机 `JWT_SECRET` 和 `AUTH_CODE_SECRET`，不要提交该文件。邮箱验证开启时需要配置腾讯云邮件推送（SES）相关环境变量和模板；生产环境不自动回退 SMTP，且默认强制邮箱验证。
2. 仅做临时本地联调时设置 `AUTH_STORE=memory`。使用持久化模式时，先设置 `AUTH_STORE=mysql-redis`、`MYSQL_DSN`、`REDIS_URL`、`API_KEY_DELIVERY_REDIS_URL` 和 `API_KEY_DELIVERY_KEK_FILE`，再执行迁移。delivery Redis URL 必须与普通 `REDIS_URL` 不同，并使用独立 ACL/逻辑数据库；生产环境建议独立实例。KEK 文件使用严格 JSON，当前 key 和轮换期 previous key 均为 base64 编码的 32 字节 AES key；Unix 生产文件不得授予 group/other 权限。

```powershell
cd services/business-api
go run ./cmd/migrate -dir migrations
```

3. 在加载环境变量后运行 Business API：

```powershell
cd services/business-api
go mod download
go run ./cmd/server
```

4. 单独运行 outbox worker。除持久化配置外，还必须设置 `NEWAPI_INTERNAL_BASE_URL`、`NEWAPI_INTERNAL_MACHINE_CREDENTIAL`、`NEWAPI_OWNER_USER_ID` 和正整数 `NEWAPI_TOKEN_PROTECTIVE_QUOTA`；保护配额的单位和值必须由固定 NewAPI Phase 0 验证确定，不用于钱包余额控制。真实 NewAPI mutation adapter 只存在于该进程。`OUTBOX_LOCK_TIMEOUT` 必须比 `NEWAPI_INTERNAL_TIMEOUT` 多 5 秒以上，避免超时任务被并发重领。

```powershell
cd services/business-api
go run ./cmd/outbox-worker
```

5. 启动控制台：

```powershell
pnpm install
pnpm run dev:console
```

复制 `apps/console/.env.example` 后访问 `http://localhost:3000/register`。Business API 与控制台的邮箱验证开关必须一致。

## 持久化集成测试

普通 `go test ./...` 使用 sqlmock 和 miniredis 验证事务边界与 Lua 原子语义，不依赖本机服务。连接专用测试实例进行真实验证时，设置以下变量后再运行测试；不要指向生产数据库或生产 Redis：

```powershell
$env:UNA_TEST_MYSQL_DSN='unaapi_test:password@tcp(127.0.0.1:3306)/unaapi_test?charset=utf8mb4&parseTime=true&loc=UTC'
$env:UNA_TEST_REDIS_URL='redis://127.0.0.1:6379/15'
cd services/business-api
go test ./... -v
```

控制台会在服务端调用 Business API `/me` 验证 access token；过期后跳转到 `/api/auth/session`，使用仅限 `/api/auth` 路径的 HttpOnly refresh Cookie 轮换令牌，再返回控制台。备案前通过 HTTP IP 测试时可临时设置 `COOKIE_SECURE=false`；正式 HTTPS 环境必须设为 `true`。

## 认证与注册风控

- Console BFF 维护 `una_device_id`，通过 `SameSite=Lax` Cookie 传递稳定设备标识；浏览器不保存认证 Token 到 `localStorage`。BFF 将设备 ID、规范化客户端 IP、User-Agent 和 request ID 作为签名元数据转发给 Business API。
- 启用 `CAPTCHA_ENFORCEMENT_ENABLED=true` 时必须配置 `CAPTCHA_PROVIDER=turnstile`、`CAPTCHA_SECRET` 和生产允许的 `CAPTCHA_ALLOWED_HOSTNAMES`；前端只读取 `NEXT_PUBLIC_CAPTCHA_SITE_KEY`，Secret 不得进入 Next.js 公共变量。
- `DISPOSABLE_EMAIL_DOMAINS_FILE` 由运营维护，一行一个小写域名；生产环境必须提供非空文件。仓库只带 `services/business-api/config/disposable-email-domains.txt.example` 示例。
- 邮箱验证码具有 TTL、发送冷却、最大尝试次数和 `EMAIL_VERIFY_LOCKOUT` 锁定窗口。
- 登录、注册、验证码和密码重置使用 `AUTH_ENUMERATION_MIN_DELAY` 加随机 `AUTH_ENUMERATION_JITTER` 统一最小时延，并通过 dummy bcrypt 降低账号枚举时序差异。

## 前端目录与 UI 调整入口

- 官网位于 `apps/site`，使用 Next.js 16 App Router 和静态导出；源码入口是 `app/page.tsx`，构建运行 `pnpm run build:site`，产物位于被 Git 忽略的 `apps/site/out/`。`out/` 只作为可再生成的构建输出，不得直接编辑或作为源码归档输入。
- 控制台位于 `apps/console`，页面、BFF 路由、环境变量和组件 Props 见 `apps/console/README.md`。
- 官网和控制台是两个独立部署边界；UI 调整不得绕过认证 Cookie、同源校验、设备标识和 BFF 代理。

## 当前续作入口

1. 首页与用户控制台 UI 已完成最终收口和用户确认；后续视觉微调不得改变认证、API Key、钱包、计费或模型目录合同。
2. 腾讯 SES 模板 `54410`、`54416` 的历史 E2E 曾通过：2026-07-24 已在历史服务器快照 `http://<historical-snapshot-host>:8080` 验证注册和密码重置完整链路；该快照不能替代当前验收。当前服务器已确认注册验证码真实投递和注册可用，但密码重置使用 `https://unaapi.com/reset-password?token={{token}}`，域名 DNS、HTTPS 与链接访问尚未作为备案前入口验收；当前密码重置 E2E 保持待完成。当前验收入口统一为 `http://<preview-host>:8080`。详见 `docs/aegis/work/2026-08-20-email-font-licensing-review.md`。
3. 继续推进 `deepseek-v4-flash` 真实准入：直连中国移动上游已通过，但仍需配置 NewAPI 真实渠道、核对可计费日志、补齐价格/上游账单和 Business Billing ingest；证据完整前不得把模型从 `candidate` 提升为 `enabled`。
4. 在受控环境完成正式 OpenResty 网关、保护配额、100/500/1000 并发 P99、Redis HA、生产 Billing ingest/settlement/reconcile 闭环和 Batch D 对账验证。
5. 取得支付宝/微信商户资质与真实凭据后，完成沙箱/小额实付、二维码、验签回调、重复通知、查单、关单和钱包入账验收。

当前集成基线已在 `codex/v1-release-integration` 形成；`codex/m2-m3-parallel` 已完成 M2/M3 服务器测试与备案前业务栈 release `20260719-1bdaaf6`，并在 2026-07-24 通过 `20260724-ses-ca-2` 修复 Business API runtime 缺少 CA 证书导致腾讯 SES HTTPS 调用失败的问题。`deepseek-v4-flash` 已完成真实移动上游直连 Smoke，腾讯 SES 邮箱真实 E2E 已完成；NewAPI 真实渠道/可计费日志/价格证据、公网网关、生产计费闭环、真实支付、异机备份、监控告警、备案和正式发布仍未完成。

Business/Console/Admin 版本化发布固定使用四参数 `install-release.sh <release> <source-archive> <commit> <newapi-git-bundle>`；第四个参数必须是已批准的 `new-api-7c28993f.bundle`，其 SHA-256 为 `486312a15351db89e7efc654419df419c6c6ccc2a81d36e9d8642de9fa89d941`。生成、上传和验收步骤以 `deploy/business-initial/README.md` 的“发布输入与命令”为准。

2026-08-09 网关发布采用“构建、回环预检、仅 Worker 更新、缓存 ready/epoch 检查、Nginx 原子切流”的升级路径。不得把 Docker 容器创建或端口声明视为可切流证据：必须确认 Docker 运行态实际发布 `127.0.0.1:18081`、无 Key 返回 `401`、缓存已 ready、`/api/*` 未公开，并在任一失败时停止候选 gateway 和恢复旧版本。网关还必须同时加入 private（访问 Redis/NewAPI）和非 internal frontend（承载回环端口发布）网络；Nginx reload 后应轮询新 vhost 接管，不能以优雅交接窗口中的一次旧 `404` 触发回滚。详细换机与回滚步骤见 `NEW_DEVICE_SETUP.md`。

## 钱包 outbox Worker

持久化模式完成迁移后，钱包 Redis 派生缓存由独立 Worker 维护，不由 HTTP 进程“尽力而为”更新：

```powershell
cd services/business-api
go run ./cmd/outbox-worker
```

Worker 只领取已注册处理器对应的 `wallet.balance.changed`，不会误消费注册等其他 outbox 事件。事件失败进入指数退避，超过最大次数进入 `dead_letter`；进程在处理期间崩溃时，超过锁租期的事件可由其他 Worker 重领。Redis 钱包 Hash 保存 `balance`、`freeze_balance` 和单调递增 `version`，Lua 会拒绝旧版本覆盖新版本；相同版本相同快照视为幂等重放并刷新 TTL，相同版本不同快照视为一致性冲突。

主架构要求钱包缓存 TTL 为 30 秒，因此 Worker 默认每 10 秒从 MySQL 权威钱包表分页重放快照，避免无余额变更的活跃用户因缓存自然过期而被网关永久 fail-closed。必须保持 `WALLET_RECONCILE_INTERVAL < WALLET_CACHE_TTL`。该全量刷新是 V1 安全优先方案，扩大规模前需改为分片扫描/增量校验并保留同样的版本防倒退语义。
