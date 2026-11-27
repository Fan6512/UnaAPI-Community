# UnaAPI 监控候选栈

本目录提供备案前/上线前的监控告警候选编排，只绑定本机端口，不创建公网入口，不包含真实 Secret。首发封闭 Beta 采用最小可运营集合；多机 HA、cAdvisor 和复杂链路追踪属于后续扩展，不作为首发默认依赖。

## 基础栈

基础栈监控当前业务 Compose 网络：

```bash
cd /path/to/UnaAPI/deploy/monitoring
docker compose --env-file /etc/unaapi/monitoring/monitoring.env -f docker-compose.monitoring.yml config
docker compose --env-file /etc/unaapi/monitoring/monitoring.env -f docker-compose.monitoring.yml up -d
```

基础栈包含 Prometheus、Alertmanager、Grafana、Loki、Promtail、Node Exporter、Blackbox、MySQL exporter 和三套业务 Redis exporter。

Prometheus 通过现有 `business_private` 网络抓取 `business-api:8081/metrics`。该端点只输出按 Gin 路由模板和数据库状态聚合的数值，不输出用户、邮箱、订单号、API Key、DSN 或错误正文，也不替代需要管理员权限的 `/api/v1/admin/metrics` JSON 视图。

核心业务指标包括：

- 未结算请求数量及最老年龄；
- 计费摄取 hold、dead letter 和最近成功年龄；
- `paid` 未 `credited` 订单数量及最老年龄；
- outbox 待处理数量、最老年龄和 dead letter 数量；
- 活动渠道映射未收敛数量及最老年龄；
- Business API 请求量、5xx 数量、累计/最大耗时及进程资源。
- 邀请返利 worker 合格但未完成的日结、最老年龄、北京时间 `00:30` 前一日边界、重试积压及人工审查数量；
- 钱包余额来源投影与 `payment_order_funds` 资金守恒失败数量。

持久化业务快照由 Business API 每分钟刷新一次，单次 MySQL 查询超时为 2 秒；15 秒 Prometheus scrape 只读取进程内缓存。首次刷新未完成、刷新失败或缓存超过 2 分钟时，端点只报告 `unaapi_business_snapshot_success 0`，不继续发布旧业务值，也不返回 SQL、DSN 或错误正文。

邀请返利未完成集合与自动 worker 资格一致：历史 `rebate_business_date` 上存在当日结束前已经绑定且当前有效的邀请关系，或已经存在该日日结记录；缺失日结及 `pending`、`applying`、`retryable_failed` 属于未完成。`manual_review` 是人工处理终态，使用当前 gauge 和持久化 distinct-target counter 单独观测。北京时间 `00:30` 前，前一日超时指标固定为 0。

钱包不变量只报告当前 schema 能证明的事实：余额和冻结来源范围、充值可用投影等于订单资金 `available_amount`、充值冻结投影等于 `reserved_amount`，以及每个 `payment_order_funds` 行的金额非负和资金守恒。指标不推导用户意图或修复资金。

cAdvisor 对宿主机 cgroup 与镜像来源更敏感，作为显式增强项启用：

```bash
docker compose --env-file /etc/unaapi/monitoring/monitoring.env \
  -f docker-compose.monitoring.yml \
  --profile cadvisor \
  up -d cadvisor
```

启用前需要先确认 cAdvisor 镜像 digest 与当前内核/cgroup 兼容，再把 `cadvisor:8080` 加入 Prometheus scrape 配置，避免基础栈产生假告警。

## Gateway HA 叠加栈

只有 OpenResty production 候选栈已经在隔离 Compose project 中运行，并且 `UNAAPI_GATEWAY_NETWORK` 指向该候选栈内部网络时，才叠加 gateway HA 监控：

```bash
docker compose --env-file /etc/unaapi/monitoring/monitoring.env \
  -f docker-compose.monitoring.yml \
  -f docker-compose.gateway-ha.yml \
  config
docker compose --env-file /etc/unaapi/monitoring/monitoring.env \
  -f docker-compose.monitoring.yml \
  -f docker-compose.gateway-ha.yml \
  up -d
```

## Secret 边界

- `monitoring.env`、Grafana 密码、MySQL exporter 配置和 Redis password file 均放在仓库外，权限建议 `600`。
- `deploy/operations/health-check.sh` 通过 `OPS_TEXTFILE_DIR` 输出 node_exporter textfile 指标。
- 仓库内 Alertmanager receiver 明确命名为 `blocked_external` 且没有通知集成，表示规则可以触发但外部送达尚未验收。
- 运行 Compose 必须指定 `ALERTMANAGER_CONFIG_FILE=/etc/unaapi/monitoring/alertmanager.yml`（仓库外文件，600）；先对该实际文件执行 `amtool check-config`。不再将仓库内无接收器样例直接挂入运行栈。
- 外部文件需配置真实接收器并接入现有 route；挂载和语法检查均不证明送达。接收目标与线上触发未授权时，资金/可用性告警送达仍为 BLOCKED；不得发送通知或将静态检查写成已送达。
- 封闭 Beta 至少接入一种主通知和一种独立备用通道。短信、邮件或 Webhook 的 URL、Token、密码和路由必须在部署环境单独配置，不得写入仓库。

## 本地规则与配置验证

CI 和本地使用同一个入口：

```bash
PROMTOOL_BIN=/path/to/promtool AMTOOL_BIN=/path/to/amtool \
  node scripts/ci/verify-observability.mjs
```

该入口依次执行 Prometheus 配置检查、规则检查、规则故障注入测试和 Alertmanager 配置检查。`deploy/monitoring/prometheus/tests/unaapi.rules.test.yml` 必须精确断言 alert 标签、summary、description 和 runbook；仅验证表达式能解析不算触发证据。

## 值守 runbook

所有处置先保留查询证据，再按对应业务 owner 判断；告警消失不自动授权资金修复、重放、部署或生产变更。

### Business API 指标缺失

检查 `up{job="business-api"}`、Prometheus target 错误和 `business-api:8081/metrics` 私网连通性。若服务健康而指标缺失，核对监控容器是否加入 `business_private`，不要把 `/metrics` 暴露到公网。

### 业务快照失败

检查 Business API 和 MySQL exporter 状态，再查 Business API 脱敏日志。指标端点故意不返回 SQL/DSN 错误；数据库恢复后确认 `unaapi_business_snapshot_success` 回到 1。

### 计费结算积压

核对未结算数量、最老年龄、settlement worker 状态和失败账户。不要仅因 watermark 年龄推断上游延迟；修复前先确认请求日志、钱包交易和 `is_billed` 的幂等边界。

### 支付入账积压

核对 `paid` 未 `credited` 订单、支付回调和钱包交易。任何人工补账必须走既有幂等交易号和审计路径，禁止直接改状态掩盖缺口。

### 计费摄取死信

按 hold reason、attempt count 和脱敏日志定位归因、渠道、价格或能力缺口。修复 owner 后通过既有重试路径恢复，不直接删除 hold。

### Outbox 死信

按 event type 和 aggregate 定位唯一执行 owner，核对幂等键及目标系统状态后再重试。禁止由第二个调用方绕过 outbox 直接写远端。

### 渠道镜像漂移

核对 `desired_version`、`synced_version`、outbox 状态和 NewAPI 只读镜像。超过 60 秒未收敛时按现有 serving/retry 契约处理，不直接在 NewAPI 管理面改配置。

### 计费摄取陈旧

结合 ingest watermark、last success、last sweep 和上游日志边界判断。该年龄只是观察值，不自动等于业务延迟或丢数。

### Business API 高错误率

先按固定 Gin 路由模板比较请求量与 5xx，再检查依赖健康和脱敏 request ID。阈值要求 5 分钟至少 20 个请求，避免低流量单次错误产生噪声。

### 邀请返利日结未完成

北京时间 `00:30` 后核对前一业务日的 worker 合格用户、日结状态和 worker 最近运行。不要把没有有效邀请关系的普通返利流水计入日结对象，也不要直接补写日结或钱包。

### 邀请返利日结积压

核对未完成数量、最老业务日和 daily worker 的一分钟扫描。阈值为严格超过 10 分钟并持续 5 分钟；先定位缺失、pending、applying 或 retryable_failed，再沿唯一日结 owner 恢复。

### 邀请返利重试积压

只处理 `retryable_failed`；`manual_review` 不属于自动重试。最老重试超过 5 分钟时检查脱敏错误码及事务依赖，保留既有幂等交易号。

### 邀请返利人工审查

最近 15 分钟出现新的持久化人工审查日结目标时，按负基数、目标低于已发和风险事实处置。重复原因、released 或 rejected 不回退累计目标数；禁止用截零、直接改状态或自动扣回隐藏异常。

### 钱包不变量失败

保留只读查询证据，停止相关资金写入并核对 wallet、payment fund 和冻结来源 owner。告警只证明持久化事实不一致，不授权 SQL 修复或数据库重置。

## 外部接收器与真实送达验收

当前状态为 `blocked_external`。解除阻塞需要由运行环境提供：主接收器类型和受限 Secret、主接收人、独立备用接收器及人员、确认时限、升级时限，以及独立于业务主机的探测点。

验收必须在获得生产或等价隔离运行环境授权后执行：

1. 在仓库外生成 Alertmanager receiver 配置并通过 `amtool check-config`；Secret 不进入 Git、命令参数或普通日志。
2. 启动隔离监控栈，确认 Prometheus 的 `business-api` target 为 up，Alertmanager 接收规则产生的 alert。
3. 分别注入指标缺失、业务快照失败和至少一种业务积压；记录 Prometheus `pending → firing` 时间、Alertmanager group 和外部接收时间。
4. 由主接收人确认告警；超过约定时限时验证备用通道和升级人实际收到，不能只看提供商 API 返回成功。
5. 撤销故障并确认 alert 进入 resolved；若接收器支持 resolved 通知，同时核对外部恢复消息。
6. 保存脱敏时间戳、alert fingerprint、接收通道、确认人和升级结果；全部通过后才能把 `blocked_external` 改为 delivered。
