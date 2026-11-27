# /api/log 计费摄取门 PoC

> **状态：已冻结。** 本目录仅保留用于回归和故障复现，不再作为正式部署或运行入口。正式 owner 是 Business API 的计费摄取实现及 `services/business-api/internal/newapi/log_http_adapter.go`；历史 PoC 结论与样本只作为证据使用。

验证 architecture-v2-domestic.md 第十五节 Phase 0 第 3 项 / 12.3 表格中
`/api/log` 增量拉取与补偿的四项硬门，以及 Batch C 的 `attribution` 归属硬门。**任一未通过则计费架构判定不成立，
Batch C-Ingest 不允许开工。**

## 五项门（analyze.py 判定）

| 门 | 判定 | 通过条件 |
|----|------|---------|
| `unique_id` | 每行有 `id`；同一快照内唯一；跨快照 `created_at` 不变 | 无缺失/重复/漂移 |
| `cursor` | `(created_at, id)` 可决定性全序，`id` 破 `created_at` 平局 | 无缺字段行 |
| `idempotent` | 同一 `id` 重复拉取，计费字段永不变 | 无字段漂移 |
| `latency` | 首见 `observed_at` 减 `created_at`，算落库延迟 P99 | 有样本；输出 `recommended_overlap_seconds=max(300, 2×P99)` |
| `attribution` | 每行有稳定正整数 `token_id`，同一 log ID 归属不漂移 | 无缺失/非数字/漂移；能关联 `api_keys.newapi_token_id` |

计费字段 = `model_name, prompt_tokens, completion_tokens, quota, channel`
（见 analyze.py `BILLING_FIELDS`；真实字段名以 NewAPI 实际响应为准，
不匹配就改这一处常量）。

### 每门详解（验证时读这段）

**输入格式**：analyze.py 吃一个快照目录，每个 `*.json` 是一次
`GET /api/log/` 的抓取：`{"observed_at": <unix浮点秒>, "logs": [<原始日志行>...]}`。
快照按 `observed_at` 升序处理。run-poc.sh 每秒抓一次生成这些文件；
也可以手工构造快照喂给 analyze.py 单独跑判定（`python analyze.py <目录>`）。

1. **`unique_id`**（`gate_unique_id`）——计费主键是否存在且稳定。
   - 检查：每行必须有 `id`；同一快照内 `id` 不重复；同一 `id` 在不同
     快照里 `created_at` 不许变。
   - 破门含义：无稳定 `id` 就无法幂等去重，架构文档 1052 行明令
     **禁止用可变字段拼接伪 ID**——此门失败则整个 `/api/log` 计费方案不成立。
   - 失败输出：`row missing id` / `duplicate id ... within one snapshot` /
     `id ... created_at mutated`。

2. **`cursor`**（`gate_cursor`）——`(created_at, id)` 能否做确定性全序游标。
   - 检查：每行 `created_at` 与 `id` 齐备。多行共享同一 `created_at`
     **是预期现象**（同秒多请求），verdict 里 `created_at_collisions`
     只是计数不算失败——`id` 唯一保证平局总能被打破。
   - 破门含义：缺字段的行进不了游标序，增量拉取会漏账。
   - 失败输出：`row lacks created_at or id for cursor: ...`。

3. **`idempotent`**（`gate_idempotent`）——重复拉取会不会改历史。
   - 检查：同一 `id` 首见时记下五个计费字段元组，之后每次再见必须
     逐字段完全一致（含 `None`——字段缺失也参与比较，缺失转有值同样算漂移）。
   - 破门含义：重叠窗口策略天然会重复拉取同一行；字段会漂移则对账
     结果不可信，且无法区分「上游改数」与「本地错账」。
   - 失败输出：`id ... billing fields changed (旧元组) -> (新元组)`。

4. **`latency`**（`gate_latency`）——落库延迟分布，产出重叠窗口参数。
   - 计算：每个 `id` 取**首次被快照观察到**的 `observed_at` 减该行
     `created_at`，得落库延迟；负值视为时钟偏差丢弃。P99 用线性插值
     百分位。
   - 通过条件：有 ≥1 个有效样本。同时输出
     `recommended_overlap_seconds = max(300, 2×P99)`，这是 Batch C
     Worker 重叠窗口的初值（用法见 [cursor-design.md](cursor-design.md)）。
   - 破门含义：没有有效样本就无法估计安全重叠窗口，Batch C 不能获得可验证的 overlap 初值。
   - 失败输出：`no measurable land latency samples`。
   - 注意：`created_at` 是整秒、快照间隔 1 秒，本 PoC 的延迟分辨率
     约 ±1s；stream 请求「结束后才落库」的长尾才是真正要看的部分，
     样本里应包含 stream 流量（run-poc.sh 已混入）。

5. **`attribution`**（`gate_attribution`）——用户归属硬门。
   - 检查：字段名由 `ATTRIBUTION_FIELD` 单点校准，默认 `token_id`；每行必须是稳定正整数，不能用 `token_name` 或时间窗猜测；同一 `id` 跨快照归属不得变化。
   - 破门含义：无法稳定关联 `api_keys.newapi_token_id` 就不能确定扣费用户，禁止按名称或时间窗口猜测归属。
   - 失败输出：`row id ... missing or invalid token_id` / `id ... token attribution mutated ...` / `no rows with stable token attribution`。

**总判定**：五项 gate 全 PASS 退出码 0。单独运行 `analyze.py` 时，stdout 是完整
JSON verdict（存档用，doc 1117 行要求原始样本 + 明确 pass/fail），stderr 是人读摘要。

### 判定逻辑与真实验证

analyze.py 已用合成快照对五门跑过正/负路径测试（缺 id、重复 id、
created_at 漂移、计费字段漂移、归属漂移、乱序落库等）。2026-07-18
又在业务服务器使用真实 NewAPI 镜像完成集成验证：五门全 PASS，分页与
时间边界校准也全 PASS；证据见下方“业务服务器验证证据”。

## 相关文档

- [api-log-examples.md](api-log-examples.md) — `/api/log` 手工调用示例
  （curl + Python），校准字段名/包裹层/分页参数用。
- [cursor-design.md](cursor-design.md) — Batch C 摄取 Worker 的
  水位线 + 重叠窗口 + 24h 补拉伪代码，消费本 PoC 产出的 P99。

## 组件

- `docker-compose.yml` — NewAPI + MySQL 8 + Redis 7 + fake 上游，NewAPI 只发布到 `127.0.0.1:13001`
- `fake-upstream.conf` — 假 OpenAI 兼容上游，回带 `usage` 的 chat/stream/embedding
- `run-poc.sh` — 起栈、bootstrap NewAPI（注册 root、建渠道、建 token）、打混合流量、每秒快照 `/api/log/`、调 analyze.py
- `analyze.py` — 决定性判定五项门，退出码 0 = 全过（含 attribution）

## 运行

```bash
# NEWAPI_IMAGE 指向任意 new-api 兼容镜像（/api/log 行为不需要 Una patch）
NEWAPI_IMAGE=<new-api镜像tag> ./run-poc.sh
```

可调环境变量：`POC_PORT`（默认 13001，仅绑定回环地址）、`POLL_SECONDS`（默认 1）、`DURATION_SECONDS`（默认 60）、
`REQUESTS`（默认 30）、`KEEP=1`（保留容器不清理）。

## 已知需按真实 NewAPI 校准的点

脚本对 NewAPI 契约做了带回退的假设，第一次真实跑可能要按实际响应调整：

1. **鉴权/登录** — 先调用 `/api/setup` 创建隔离 root，再用 session cookie + `New-Api-User` 头；管理 API 必须保留尾斜杠。
2. **渠道创建 payload** — 实测使用 `{"mode":"single","channel":{...}}`，`type:1` 为 OpenAI 兼容渠道。
3. **渠道缓存生效** — 渠道创建后会轮询合成请求，最多等待 75 秒；只有 HTTP 200 后才开始正式快照和混合流量。
4. **token key 读取** — 列表只返回掩码 key；PoC 从隔离 MySQL 读取刚创建 token 的数字 ID 与原始 key，API 请求前缀拼 `sk-`。
5. **日志字段路径** — 快照请求固定携带 `type=2`，只分析消费日志，并取 `.data.items // .data.records // .data`；analyze.py 的字段名常量需对齐真实日志行。
6. **token 归属 ID（Batch C 硬门）** — 核对原始日志行是否携带**稳定的
   NewAPI token 数字 ID**（`token_id` 或等价字段，能对上 `api_keys.
   newapi_token_id`）。只有 `token_name` 或完全没有 token 标识 =
   归属方案不成立，Batch C 摄取 Worker 不能按现设计开工（见
   `docs/aegis/specs/2026-07-18-batch-c-ingest-worker.md` 第 3 节）。
7. **时间窗口边界** — 验证镜像实测为闭区间
   `[start_timestamp, end_timestamp]`；更换镜像版本时必须重新跑边界探针。

跑完后，analyze.py 的门禁摘要、P99 与重叠窗口写 stderr；run-poc.sh 的 stdout
末尾打印 3 条原始日志行，用来核对字段名。**analyze.py 的判定逻辑已用合成快照单测过正/负路径，
是可信的；不确定的是 run-poc.sh 与真实 NewAPI 的契约对接。**

## 产出物

`snapshots/` 保留每秒快照（KEEP 与否都留）。run-poc.sh 的 stdout 还包含运行状态与
原始样本，不能整体当作 JSON；字段校准后用下列命令生成纯 JSON verdict：

```bash
python analyze.py snapshots/ > verdict.json
```

`verdict.json` 与 `snapshots/` 一起作为 Phase 0 可复现证据存档。

## 2026-07-18 业务服务器验证证据

- 证据版本：`/opt/unaapi-billing-log-poc/releases/20260718-105505`
- NewAPI 镜像：`unaapi/new-api-batch-e:20260714-234019`
  （image ID `sha256:e4bba99d871c11013f5102ba3d42e2475dbbf05b11ccb172b16214ae512ecf52`）
- 样本：70 个 snapshots、61 个稳定唯一日志 ID、4059 行重复观察
- 五门：`unique_id` / `cursor` / `idempotent` / `latency` / `attribution` 全 PASS
- 延迟：P50 `1.177s`，P99 `1.550s`，`recommended_overlap_seconds=300`
- 分页：`p=1` 起、`page_size=10` 实测 61 行无重复且无漏行
- 时间边界：闭区间 `[start_timestamp, end_timestamp]`
- 归属：`token_id` 存在且跨快照稳定，能作为 `api_keys.newapi_token_id` 关联输入
- 证据完整性：源码、70 个 snapshots、verdict、边界探针与运行元数据均有 SHA-256 清单
- 清理结果：独立 Compose 容器和卷已清理，`13001` 已释放；PoC `current`
  指向该证据版本

## 验证交接（CODEX）

真实 NewAPI 上跑通并且五项 gate 全 PASS 才解锁 Batch C-Ingest；渠道镜像同步仍按既有 Batch C-ChannelMirror 计划执行。步骤：

1. 选定镜像：`NEWAPI_IMAGE=<tag> ./run-poc.sh`（需 docker compose、curl、
   jq、openssl、可用 Python；Windows 下注意 `python3` Store stub 已自动跳过）。
2. bootstrap 若在登录/建渠道/建 token 任一步 fail，按「校准点」1–4 改
   run-poc.sh 对应段；可先用 [api-log-examples.md](api-log-examples.md)
   手工探测真实响应 shape。
3. 看 run-poc.sh 的 stdout 末尾三条原始日志行，核对 analyze.py
   `BILLING_FIELDS`、`ATTRIBUTION_FIELD` 与 `id`/`created_at` 字段名；不符只改
   对应顶部常量，无需重新起栈。然后运行
   `python analyze.py snapshots/ > verdict.json` 单独重判。
4. 交付物：纯 JSON `verdict.json` + `snapshots/` 目录存档 +
   实测 P99 与 `recommended_overlap_seconds`。
5. 判定：五项 gate 全 PASS（退出码 0）= 硬门解锁；将 verdict 的
   `recommended_overlap_seconds`（不是裸 P99）写入 `INGEST_OVERLAP_SECONDS`；任一 gate FAIL =
   计费架构判定不成立，回报失败输出原文，不开工 Batch C-Ingest。
