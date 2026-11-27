# Payment 支付域

## 决策

用户仅选择支付宝或微信；服务端以 `(payment_channel, payment_method)` 选择适配器。订单创建时固定内部 `payment_channel`，不向公开 API 返回；切换默认渠道只影响新订单。现有官方适配器通过 GoPay `v1.5.122` 接入，类型不越过 `Gateway` 边界。2026-10-09 按服务商新口径实现友钱固定收银台链接与 MD5 JSON 回调适配器；配置完整凭据才可注册，但真实联调和生产启用尚未完成。

## 安全与一致性

- 金额全程使用整数分；钱包入账时 `分 × 100` 转换为万分之一元，禁止浮点换算。
- 新订单先写入本地 `pending`，再调用渠道下单，避免孤儿渠道订单。
- 状态主链路为 `pending → paid → credited`。渠道支付成功不等于钱包已到账。
- 钱包交易号固定为 `payment:<order_no>`；回调或主动查单重试均复用该幂等键。
- 微信回调直接传入原始 `*http.Request`，保留 `Wechatpay-*` 请求头并使用平台证书公钥验签，再以 APIv3 Key 解密。
- 支付宝支持公钥模式和证书模式，回调使用 RSA2 验签；支付时间按 Asia/Shanghai 解析后存 UTC。
- 回调正文上限 1 MiB；用户订单路由必须经过 JWT 认证，订单查询和取消均校验所有权。
- 密钥只从文件或环境变量读取，不记录私钥、证书内容或 APIv3 Key。
- 本阶段所有渠道只允许整单全额退款：金额等于原支付金额，且该订单充值资金全额仍可用。已消费、提现、退款或被其他请求预留的订单不能整单退回；不支持退剩余余额。相同退款请求沿用稳定请求号，明确失败后释放原预留，未知结果保持预留；真实退款渠道尚未接通。

## 路由

认证路由：

- `GET /api/v1/payments/methods`
- `POST /api/v1/payments/orders`
- `GET /api/v1/payments/orders`
- `GET /api/v1/payments/orders/:order_no`
- `POST /api/v1/payments/orders/:order_no/cancel`

订单详情仍执行主动查单。友钱仅在 HTTP 200、`code=0` 且整个 `data` 字段缺失时返回 `ErrQueryUnavailable`；服务层沿用既有逻辑重新读取本人本地订单，并记录不含订单号、凭据或原始响应的 `payment_query_data_missing` 告警。这不代表远端确认待付或订单不存在，不更新状态或资金；显式 null、无效数据、错误签名、金额及身份冲突仍保留原校验。独立支付对账 Worker 的历史镜像不会随 Business 更新自动改变。

公开回调路由（仅依赖渠道签名认证）：

- `POST /api/v1/payment-callbacks/alipay`
- `POST /api/v1/payment-callbacks/wechat`
- `POST /api/v1/payment-callbacks/youqian/alipay`
- `POST /api/v1/payment-callbacks/youqian/wechat`
- `POST /api/v1/payment-callbacks/youqian`（提供给服务商的统一入口）

回调绑定固定渠道，不能根据当前默认渠道选择验签凭据。友钱统一入口按 wayCode 分发，适配器对完整原始参数验签并核对 agentNo、mchNo、成功状态、支付方式、订单及金额；只在钱包处理成功后回复纯文本 `SUCCESS`。2026-10-12 最新口径：收银台链接 amount 为元，回调 amount 为整数分，直接与后台原订单分金额比较；不再乘 100。successTime 按北京时间 `yyyy-MM-dd HH:mm:ss` 解析并保存 UTC。历史样例不是当前商户签名验收证据。

创建订单请求：

```json
{"payment_method":"alipay","amount":100}
```

`amount` 单位为分，范围 100～9,999,999,999。

## 运行配置

未配置真实凭证时，保持 `PAYMENT_ENABLED_METHODS` 和 `PAYMENT_CHANNELS` 均为空，服务正常启动但返回空的可用支付方式列表。生产环境一旦启用支付，必须同时设置：

```text
PAYMENT_ENABLED_METHODS=alipay,wechat
PAYMENT_CHANNELS=alipay_main,wechat_main
PAYMENT_ALIPAY_CHANNEL=alipay_main
PAYMENT_WECHAT_CHANNEL=wechat_main
```

`PAYMENT_CHANNELS` 注册可处理订单的渠道；两项默认渠道配置只决定新订单。停接新单时保留原渠道配置及凭据，直至相关订单和资金义务处理完毕。渠道标识固定对应同一支付平台和商户，换商户需另行设计新标识，不能覆盖已有标识的商户身份。

友钱候选配置（不得用他人历史样例凭据代替本商户资料）：

```text
PAYMENT_ENABLED_METHODS=alipay,wechat
PAYMENT_CHANNELS=youqian_main
PAYMENT_ALIPAY_CHANNEL=youqian_main
PAYMENT_WECHAT_CHANNEL=youqian_main
YOUQIAN_CASHIER_URL_FILE=<含固定收银台链接的受控文件>
YOUQIAN_MD5_KEY_FILE=<本商户回调验签密钥文件>
YOUQIAN_AGENT_NO=<本服务商编号>
YOUQIAN_MCH_NO=<本商户编号>
```

固定链接当前仅接受 `https://cashier.cardinfo.com.cn/cashier/pages/hub/default/?token=...`，令牌不写入源码或日志。2026-10-09 用户确认：目前提供的是临时测试固定链接，后续服务商会提供专属固定链接；测试链接已取得，专属链接仍待提供。链接通过 `YOUQIAN_CASHIER_URL_FILE` 配置，无须硬编码或修改二维码逻辑；测试链接尚未验证可用性、商户归属或回调凭据匹配，不能据此启用实付。每笔先创建本地订单，再添加两位小数的 amount 与独立 mchOrderNo。充值页使用本地二维码组件展示链接，每 5 秒读取订单状态，只有 credited 表示到账；修改金额/方式会移除原付款码，不代表原订单已关单。

查单和关单合同尚未提供：当前读取仅返回本地状态，缺回调不能主动补查；取消明确失败，不改变本地订单；本地 15 分钟时间不代表远端付款码失效，不能自动推断过期。收银台链接没有已确认的限制支付方式参数，实际回调方式与订单选择不一致会拒绝入账；上线前须验证收银台能否限定方式或另行确认处理规则。配置可启动不等于真实支付已验收。

支付宝：

- `ALIPAY_APP_ID`
- `ALIPAY_PRIVATE_KEY_FILE`
- `ALIPAY_NOTIFY_URL`
- 普通公钥模式：`ALIPAY_PUBLIC_KEY_FILE`
- 证书模式（三项必须一起配置）：`ALIPAY_APP_CERT_FILE`、`ALIPAY_ROOT_CERT_FILE`、`ALIPAY_PUBLIC_CERT_FILE`
- `ALIPAY_PRODUCTION`，默认 `true`

微信：

- `WECHAT_PAY_APP_ID`
- `WECHAT_PAY_MCH_ID`
- `WECHAT_PAY_SERIAL_NO`
- `WECHAT_PAY_API_V3_KEY`
- `WECHAT_PAY_PRIVATE_KEY_FILE`
- `WECHAT_PAY_NOTIFY_URL`

公共商品描述可通过 `PAYMENT_SUBJECT` 覆盖。生产回调 URL 必须使用 HTTPS。

## 数据库

执行现役迁移链，新增 `0033_payment_channel.sql` 保存订单及退款的渠道归属，唯一约束改为 `(payment_channel, transaction_id)`。该迁移要求订单和出账表为空；意外发现记录时拒绝执行，不猜测归属。新订单号为 `M` 加 19 位数字，使用加密随机数与数据库唯一约束。

## 无凭证验证边界

当前自动验证覆盖：领域状态机、回调重试幂等、主动查单入账、订单所有权、HTTP 原始回调传递、MySQL NULL 扫描、整数金额解析、test/vet/build；race 测试需在具备 CGO/GCC 的构建环境执行。真实支付宝/微信签名、平台证书拉取、扫码支付和回调送达必须在取得商户凭证后分别完成沙箱/小额实付验收。

截至 2026-10-08，当前工作树支付相关 Go 测试、全量 Go vet/build、Console 13 个文件共 134 项测试及类型检查通过；全量 Go 测试仍有两处 Windows 文件权限检查失败，已在未改动基线复现。真实 MySQL 测试因未配置 `MYSQL_TEST_DSN` 跳过；`0033` 迁移、race 和真实支付尚未验证。以上是代码验证，不表示已提交、部署或支付上线。原始范围记录见 [验证证据](../../../../.ai/evidence/2026-10-08-payment-channel-compatibility.json)。

同日整单退款规则更新后，支付相关测试、相关 vet 与全量 Go build 再次通过。新增测试覆盖部分/超额金额拒绝、已消费订单拒绝、整单预留、同请求重试、重复申请拒绝，以及 MySQL SQL mock 验证拒绝发生在资金写入前；真实 MySQL 集成夹具已更新但未运行，不能据此宣称真实退款已验收。

## 友钱接入待补资料

接入依据为[友钱服务商 API 文档](https://www.yuque.com/kayouzhifufuwuyouxiangongsi/umoneybox/fx2lmma8lmgpun06?singleDoc)。当前不实现渠道管理后台、权重路由或自动切换；一个支付方式只配置一个默认渠道。

| 资料 | 需服务商明确的内容 |
|---|---|
| 环境与商户 | 本商户固定收银台链接、agentNo、mchNo、回调密钥；测试/正式区分及白名单要求；凭据通过安全配置提供 |
| 收银台方式 | 支付方式是否可限定、用户切换方式如何处理；同订单重复扫码/付款行为；手机浏览器付款路径 |
| 时间 | 查单/退款接口的时间类型与单位；回调金额为整数分（2026-10-12 用户最新确认），successTime 为北京时间 |
| 签名 | 本商户 MD5 签名测试向量与通知实例、密钥归属；后续查单/退款响应验签规则，不能用他人历史样例证明验签通过 |
| 关单与失效 | 关单/取消接口、订单有效期，以及付款与关单并发时的查询和通知行为 |
| 回调配置 | 通知地址如何设置、是否按支付方式分别配置、测试回调条件；文档约定成功后回复纯文本 SUCCESS |
| 超时与重试 | 同订单号重试的幂等约定、请求超时后的查单策略、查无订单返回，以及订单号/金额限制 |
| 退款 | 已确认本阶段仅整单全额退款，不再将部分退款能力列为接入前置；仍需全额退款请求/响应/通知样例、退款查单与重试幂等合同 |

本轮验证（2026-10-09）：支付与 server Go 测试、全量 Go vet/build、Console 14 个文件共 137 项测试、typecheck/生产构建通过；覆盖元金额转换、北京时间、签名篡改/重复字段/错误商户拒绝、统一回调、重复通知仅入账一次、本地超时不推断失效、真实 QR 渲染及重复提交阻断。详见 [本轮证据](../../../../.ai/evidence/2026-10-09-youqian-cashier-callback.json)。真实 MySQL、服务商签名联调、查单/关单/退款和生产操作仍未验证。取得资料后完成隔离迁移与真实沙箱验收，再决定启用。

2026-10-10 内部验证：独立 MySQL 8.4.10 空库迁移至 `0033`、生产数据库副本从 `0023` 升级至 `0033`、支付相关真实 MySQL 集成及 race 测试通过。修正低于最低充值金额的退款测试订单，仍只退原支付全额。新版后端与控制台在副本上登录、刷新、退出、钱包及充值记录 HTTP 联测通过；使用独立模拟凭据的支付宝/微信订单、错误回调拒绝与重复回调单次入账通过，没有调用真实渠道或发生实付。完整仓库 Go 单元测试及后端构建通过，该轮未启用数据库集成；全量带 MySQL 测试仍被统计模块要求 `8.4.11` 的门禁阻挡。正式后端和数据库未升级，商户资料、真实扫码回调、远端查单/关单/退款及商业上线门禁尚未完成，不表示支付已上线。详见 [内部验证证据](../../../../.ai/evidence/2026-10-10-login-console-payment-internal-checks.json)。

2026-10-10 生产发布更新：用户明确批准空旧表/旧列删除及发布范围后，已完成私有备份恢复校验、0024–0033 迁移、版本目录/current 切换和 Nginx 校验后重载。保留 6 个账号与普通用户 5%/代理 10% 返利比例；正式友钱凭据只读挂载到 business-api，真实值不写入仓库。发布源为 `codex/youqian-release-20261010` 的 `011f15f640fc3994e52f7631d097ad5523c555c9`，保留最新导航布局和手动换码；显式配置两个正式域名来源，统一回调仅该路径跳过裸域到 www 的跳转，避免 POST 通知失效。充值页 https://www.unaapi.com/console/checkout 已开放；回调 https://unaapi.com/api/v1/payment-callbacks/youqian 外部 POST 非法签名返回 400 且不跳转。158 项 Console 测试、类型检查、实际镜像构建、双域名认证/订单读取和公开 HTTPS 检查通过。只创建一笔未付款 10 元测试订单并保留记录，钱包未变；没有助手实付或伪造成功回调。真实收款、服务商成功通知及实际入账等待用户扫码验收，远端查单/关单/退款仍未接通，推理/计费/生产 Worker 和无关写入口继续关闭。旧“尚未部署”记录属于此前日期或候选范围。详细证据见 `.ai/evidence/2026-10-10-youqian-production-release.json`；当前工作树的其他未提交内容继续保留，生产来源为上述隔离发布分支。
