# 摄取游标 / 重叠窗口设计（Batch C Worker 伪代码）

对应 architecture-v2-domestic.md 1052 行硬门与 1119 行策略：
**水位线 + 重叠窗口**，重叠窗口取 `max(5分钟, 2×实测落库P99)`，
另对最近 24 小时周期性补拉。2026-07-18 业务服务器实测 P99 为 `1.550s`，
因此当前 `overlap` 初值取下限 `300s`。

## 为什么不是纯游标翻页

`/api/log` 的 `id` 单调但**落库有延迟**（stream 结束后才写库）：按
`id > last_id` 拉会永久漏掉「id 小但落库晚」的行。所以：

- **时间窗口**（`start_timestamp`/`end_timestamp`）负责圈定拉取范围；
- **重叠窗口**负责容忍落库延迟——每轮把窗口起点回退 `overlap` 秒，
  凡是延迟 ≤ overlap 的行必然在某一轮被扫到；
- **`(created_at, id)` 游标**只用于**去重判定**（哪些行已入库），
  不用于圈定范围；
- **24h 补拉**兜底极端延迟（重启、DB 卡顿导致落库 > overlap 的行）。

## 状态（持久化，落 Worker 自己的库）

```text
state = {
  watermark:      unix秒   # 已确认完整摄取到的时间点（含 overlap 保护前）
  overlap:        秒       # max(300, 2 * P99)，来自 PoC 实测，可配置热更
  last_sweep_at:  unix秒   # 上次 24h 补拉完成时间
}
insert_or_verify(row) -> inserted  # 新增返回 true；冲突时强制校验既有计费字段与 token_id
```

## 主循环（初始每 1 分钟一轮）

```text
function insert_or_verify(row):
    inserted = INSERT INTO billing_log(id, created_at, token_id, model_name,
                       prompt_tokens, completion_tokens, quota, channel, ...)
               VALUES (...)
               ON CONFLICT(id) DO NOTHING
               RETURNING id
    if inserted:
        return true

    existing = SELECT token_id, model_name, prompt_tokens,
                      completion_tokens, quota, channel
               FROM billing_log WHERE id = row.id
    if billing_tuple(existing) != billing_tuple(row)
       or existing.token_id != row.token_id:
        rollback current round
        alert "stable log fields drifted"
        raise GateBroken                  # 禁止推进 watermark，必须人工介入
    return false                         # 完全相同的重复行，无副作用

loop every 60s:
    now    = time()
    start  = state.watermark - state.overlap     # 回退重叠窗口
    end    = now
    rows   = fetch_all_pages(start, end)          # 翻页到空，见 api-log-examples.md

    begin transaction
    for row in rows (order by (created_at, id)):  # 确定性全序，门禁之 cursor
        assert row.id and row.created_at          # 门禁之 unique_id
        assert row.token_id is stable positive integer  # 门禁之 attribution
        insert_or_verify(row)                     # 冲突时强制执行 idempotent 校验

    # 水位线推进：不能推到 now —— end 附近的行可能还没落库。
    # 推到 now - overlap：早于该点的行，凡延迟 ≤ overlap 都已被本轮或更早轮扫到。
    state.watermark = max(state.watermark, now - state.overlap)
    persist(state)
    commit transaction
```

## 24h 补拉（兜底，低频）

```text
loop every 6h:                       # 频率可调，一天扫满 4 次
    # 只补拉主循环已宣称完整的区间，避免把 overlap 内的新鲜行误报为 late_row。
    end   = state.watermark
    start = max(end - 24*3600, business_start_at)
    rows  = fetch_all_pages(start, end)

    begin transaction
    for row in rows:
        inserted = insert_or_verify(row)           # RETURNING id 明确区分新增与冲突
        if inserted:
            metric.late_row += 1                   # 已确认完整区间仍出现新 ID，才算主循环漏行
                                                   # 持续非零说明 overlap 估小了，调大并告警
    state.last_sweep_at = time()
    persist(state)
    commit transaction
```

## 边界与不变量

1. **窗口边界闭开性**：验证镜像实测为闭区间
   `[start_timestamp, end_timestamp]`。Worker 按闭区间发起请求；仍保守地在
   窗口两端各多留 1 秒，靠 `ON CONFLICT` 去重，宁可重拉不可漏拉。
   更换 NewAPI 镜像版本时必须重新校准该边界。
2. **首次启动**：`watermark = now - 24*3600`（拉一整天历史）；或从业务
   上线时间起。
3. **翻页期间新行写入**：窗口内翻页时上游仍在落库，页尾可能抖动。
   `end = now` 的行本轮拉不全没关系——watermark 只推进到 `now - overlap`，
   下一轮必然重扫这段。
4. **overlap 热更**：上线后持续采集落库延迟分布（对账时 `created_at` 与
   首次入库时间差即是），P99 漂移则更新 overlap。PoC 值只是初值。
5. **崩溃恢复**：watermark 持久化在 upsert 同一事务提交之后；崩溃最坏
   效果 = 重拉一轮窗口，幂等 upsert 保证无副作用。
6. **判定失败即停**：冲突时必须比较计费字段与 `token_id`，不能把校验写成
   可选项。发现字段漂移（idempotent/attribution 破门）或 `id`/`created_at`
   缺失（unique_id 破门），立即回滚本轮、停止推进 watermark 并告警；人工确认前不继续。

## 与五门的对应

| 门 | 本设计依赖它的地方 |
|----|-------------------|
| unique_id | `ON CONFLICT(id)` 去重的前提；id 缺失/漂移则去重失效 |
| cursor | `(created_at, id)` 全序保证批内处理顺序确定、可重放 |
| idempotent | 重复拉取（重叠窗口天然重复）直接丢弃而不产生错账 |
| latency | P99 决定 overlap 初值；补拉 late_row 指标监控其持续有效性 |
| attribution | `token_id` 固定日志归属；冲突时漂移即停摆，禁止按名称或时间窗猜测 |
