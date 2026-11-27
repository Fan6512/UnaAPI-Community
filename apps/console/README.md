# UnaAPI 用户控制台

## 定位

apps/console/ 是 UnaAPI 自研的 Next.js 用户控制台与公开开发者前端，负责认证、账户设置、API Key 生命周期、钱包查询、模型广场、Playground 和接入文档。它不是 new-api 管理端，也不向用户暴露 new-api 品牌或管理端点。

技术基线：Next.js App Router、React、TypeScript。脚本见 package.json：dev、build、start、typecheck、test。

## 页面地图

| 路径 | 作用 | 主要组件/数据 |
| --- | --- | --- |
| / | 根入口/跳转入口 | 页面元数据 |
| /login | 邮箱密码登录与微信扫码登录 | LoginForm、微信 OAuth BFF |
| /register | 注册与邮箱验证码 | RegisterForm、法律链接 |
| /forgot-password | 申请密码重置 | ForgotPasswordForm |
| /reset-password | 使用 token 重置密码 | ResetPasswordForm |
| /console | 控制台首页 | DashboardShell、账户/模型概览 |
| /console/keys | API Key 管理 | APIKeyManager |
| /console/billing | 钱包余额和流水 | WalletOverview |
| /console/referral | 邀请链接、钱包返利金与每日结算只读界面；不提供旧逐笔释放或提现操作 | Referral overview、daily settlements |
| /console/checkout | 当前充值收银台演示 | CheckoutDemo |
| /console/account | 账户设置 | AccountSettings |
| /models | 公开模型广场；只展示 active + enabled | CatalogModel[] |
| /models/:model | 公开模型详情；candidate/disabled/deprecated 统一不可见 | CatalogModel |
| /console/playground | 登录后非流式文本调试 | PlaygroundShell |
| /docs | 公开接入概览 | DocsShell、CodeBlock |
| /docs/getting-started | 服务端快速接入与错误处理 | DocsShell、CodeBlock |
| /docs/mobile | 移动端安全接入、弱网与上线检查 | DocsShell、CodeBlock |

## BFF API 路由

控制台浏览器只请求同源 /api/*，由 Next.js Route Handler 代理到 Business API。状态变更路由必须通过同源校验；认证令牌放在 HttpOnly Cookie，不写入 localStorage。

### 认证

UnaAPI 产品设计提供两种登录方式；微信入口由 `NEXT_PUBLIC_WECHAT_LOGIN_ENABLED=false` 默认关闭，关闭时点击入口仅提示“微信登录正在准备中，暂未上线”。邮箱绑定不是服务端强制门禁；后续前端在首次充值前提示风险且不阻断充值：丢失微信、开放平台主体迁移或 `unionid` 变化时，未绑定邮箱/未设置密码的账户可能无法自行恢复。

- 邮箱密码：注册时必须完成邮箱验证码验证；登录时使用邮箱和密码。
- 微信扫码：首次扫码可自动创建普通账号；未绑定邮箱的微信账号没有密码登录能力。登录后通过邮箱验证码绑定邮箱并设置密码，绑定完成后同时支持微信扫码和邮箱密码登录。

微信不作为密码找回方式。微信 OAuth 的 BFF 代理契约已完成，但 business-api 的一次性 state 目前仍为进程内存储；Redis/数据库持久化及多实例、重启验证完成前，不宣称微信登录生产可用。

| 方法 | 路径 | 用途 |
| --- | --- | --- |
| POST | /api/auth/login | 登录 |
| POST | /api/auth/logout | 注销 |
| POST | /api/auth/refresh | 刷新令牌 |
| POST | /api/auth/register | 提交注册 |
| POST | /api/auth/registration-code | 获取邮箱注册验证码（非图形/短信 CAPTCHA） |
| POST | /api/auth/forgot-password | 申请密码重置 |
| POST | /api/auth/reset-password | 提交密码重置 |
| GET | /api/auth/session | 查询/恢复会话 |
| GET | /api/auth/wechat/start?return=/console | 发起微信扫码登录 |
| GET | /api/auth/wechat/callback | 处理微信 OAuth 回调并建立会话 |

### 账户、密钥和钱包

| 方法 | 路径 | 用途 |
| --- | --- | --- |
| PATCH | /api/account/password | 修改当前账户密码 |
| GET | /api/keys | 查询当前用户 API Key 列表 |
| POST | /api/keys | 创建 API Key |
| GET | /api/keys/:id | 查询单个 API Key/异步操作状态 |
| DELETE | /api/keys/:id | 请求吊销 API Key |
| POST | /api/keys/:id/consume | 一次性领取创建后的密钥明文 |
| GET | /api/wallet | 查询金额、冻结金额与可直接消费的返利金 |
| GET | /api/wallet/transactions | 查询钱包流水 |

现役钱包扣减顺序为活动赠金 → 充值 → 返利金。只有实际消费的充值资金形成返利结算基数；返利金直接用于 API 消费，保持独立来源归因。系统不提供 promo conversion API、BFF 或 UI。

### 模型目录与 Playground

| 方法 | 路径 | 用途 | 上游/安全边界 |
| --- | --- | --- | --- |
| GET | /api/models | 获取公开模型目录 | 代理 Business API `/api/v1/models`；只接受公开 DTO 精确字段 |
| GET | /api/models/:model | 获取公开模型详情 | 404/503 使用中性响应，不公开 provider、渠道、状态或价格 |
| POST | /api/playground/chat | 登录后发送一次非流式文本请求 | 同源校验、会话复验、每次重新确认 enabled；raw API Key 不回显、不缓存 |

Playground 请求属性：`api_key`、`model`、`prompt`。服务端只向 `UNA_API_BASE_URL` 指定的 UnaAPI 网关发送 OpenAI 兼容 `POST /v1/chat/completions`，不访问或暴露上游管理端点。

## 主要组件 Props 与 DTO

### 通用布局与认证组件

| 组件 | Props | 说明 |
| --- | --- | --- |
| Brand | { compact?: boolean } | Una 品牌标识；紧凑模式用于窄布局 |
| AuthShell | { eyebrow, title, description, children } | 认证页面统一外壳 |
| DashboardShell | { active, children } | 控制台导航和布局外壳 |
| AccountSettings | { user: AuthUser } | 账户信息与修改密码 |

### 认证交互组件

| 组件 | Props | 说明 |
| --- | --- | --- |
| LoginForm | { notice?: string } | 邮箱密码登录和微信扫码入口；验证码挑战按配置启用 |
| RegisterForm | 无 | 邮箱、验证码、密码和协议确认 |
| ResetPasswordForm | { token: string } | 使用重置 token 提交新密码 |
| ForgotPasswordForm | 无 | 发起密码重置邮件 |
| CaptchaChallenge | { action: login | register, onToken: (token: string) => void } | 生成登录/注册验证码 token |

### 业务组件

| 组件 | Props | 说明 |
| --- | --- | --- |
| APIKeyManager | { initialKeys: APIKeyItem[], initialError?: string, pollIntervals?: { fast: number, slow: number } } | 创建、轮询、一次性领取和吊销 API Key |
| WalletOverview | `{ wallet, transactions, rechargeRecords, transactionAvailable?, rechargeRecordsAvailable?, error? }` | 从同一钱包响应展示金额、返利金与冻结金额，并将钱包流水和到账充值记录分开展示 |
| CheckoutDemo | 无 | 当前充值流程占位/演示，不代表支付已完成 |
| PlaygroundShell | { models: { model, display_name }[], initialModel: string, initialError?: string } | API Key 只保存在组件内存，提交到同源 BFF |
| DocsShell | { active: overview \| getting-started \| mobile, title, description, children } | 公开开发者文档统一外壳 |
| CodeBlock | { label: string, children: string } | 展示不可执行的接入示例 |

### 公开模型 DTO

`CatalogModel` 只包含以下属性：

- `model`：UnaAPI 公共别名；
- `display_name`：公开展示名；
- `type`：text、image、video、embedding、audio、rerank、moderation；
- `pricing_unit`：per_token、per_image、per_second、per_request；
- `capabilities`：vision、function_calling、json_mode、thinking、streaming；
- `max_context`：正整数上下文长度；
- `api_format`：openai 或 custom；
- `playground_supported`：是否允许登录后 Playground。

解析器采用精确字段白名单；出现价格、provider、status、v1_status、upstream、channel 或 evidence 等额外字段时整条响应 fail-closed。

### API Key 类型

KeyStatus：pending、active、revocation_pending、revoked。

DeliveryStatus：not_ready、ready、consumed、expired。

OperationStatus：pending、provisioning、retry_wait、failed、active、revocation_pending、revoked。

APIKeyItem 主要属性：

- id、name、status
- key_prefix?、key_suffix?
- delivery_status、delivery_expires_at?、delivery_consumed_at?
- last_error_code?、last_used_at?、revoked_at?
- created_at、updated_at

### 钱包类型

WalletView：id、balance、freeze_balance、version、updated_at。

WalletTransactionView：id、type、amount、balance_after、transaction_no、related_order_id?、related_log_id?、created_at。

## 环境变量

来源：apps/console/.env.example。生产环境必须通过受控 Secret 注入，禁止提交真实值。

| 变量 | 作用 | 暴露边界 |
| --- | --- | --- |
| BUSINESS_API_URL | 服务端 BFF 访问 Business API 的地址 | 仅服务端 |
| UNA_API_BASE_URL | Playground 服务端转发到 UnaAPI 网关的 Origin | 仅服务端；禁止 NEXT_PUBLIC_ 前缀 |
| NEXT_PUBLIC_SITE_URL | 注册页法律链接和站点基地址 | 可公开 |
| COOKIE_SECURE | 是否为认证 Cookie 设置 Secure | 生产 HTTPS 必须为 true |
| NEXT_PUBLIC_EMAIL_VERIFICATION_REQUIRED | 控制开发/生产邮箱验证码要求 | 可公开，但生产不可关闭 |
| NEXT_PUBLIC_CAPTCHA_SITE_KEY | 浏览器端验证码 Site Key | 可公开 |
| BFF_METADATA_SECRET | BFF 与 Business API 的签名元数据共享密钥 | 仅服务端，不能使用 NEXT_PUBLIC_ 前缀 |
| TRUST_PROXY_CLIENT_IP | 是否信任反向代理清理后的客户端 IP | 仅在代理边界明确时启用 |
| CONSOLE_ORIGIN | 状态变更请求的公开 Origin 校验值 | 仅服务端配置 |

## UI 重做边界

- 前端集中在 `apps/console/`（控制台、模型广场、Playground、文档）和 `apps/site/`（官网）；UI 重做优先限制在这两个目录。
- 可重做组件样式、布局和页面组合，但不要改变现有 BFF 路径、状态枚举和字段语义，除非同步更新契约与测试。
- 认证 Cookie、同源校验、设备标识和服务端代理逻辑属于安全边界，UI 调整不应绕过。
- 官网和控制台共享品牌方向，但不要通过复制 new-api 前端来实现。
- 生产邮件使用腾讯云邮件推送 API；注册验证码和密码重置模板审核状态是上线前置条件。
