# UnaAPI Production Gateway 候选模板

## 状态与硬边界

本目录是 Lane E 的**生产源码/配置候选**，不是部署结果，也不是上线批准。本轮不修改活动 `current`、域名、站点 Nginx、`redis-delivery`、`redis-newapi`，不连接生产数据，不创建 Redis Cluster，也不实现跨多个 OpenResty 实例的全局限流。

单机 `docker-compose.gateway.yml` 只证明配置和进程拓扑可表达：一主一从 Redis、三个 Sentinel、HAProxy master-only 稳定端点和一个 OpenResty gateway。它不提供主机、机架、可用区或网络故障域级 HA。

**真实生产的三个 Sentinel 必须分别部署到独立故障域。** Redis 主从也必须按容量、RPO/RTO 和故障域要求分布。把三个 Sentinel 放在同一台主机上，只能作为候选配置或进程级演练，不能宣称主机级高可用。

## 拓扑与 owner

```text
客户端 -> OpenResty gateway
           | 单实例 shared dict：IP/Key 速率 + 全局/Key 并发
           v
        HAProxy:6379（AUTH + INFO replication，仅接受 role:master）
           |
      Redis master <-> Redis replica
           ^
   Sentinel-1 / Sentinel-2 / Sentinel-3
```

OpenResty 只连接 `haproxy:6379`。HAProxy 对两个 Redis 节点执行认证健康检查，并且只有返回 `role:master` 的节点可接收流量；节点被标记 down 时使用 `on-marked-down shutdown-sessions` 关闭旧会话。切主窗口内任何 Redis 错误继续返回 503，不允许 fail-open。

## 文件

- `docker-compose.gateway.yml`：单机候选拓扑、持久卷、loopback 端口和内部网络。
- `haproxy/haproxy.cfg.template`：认证、master-only 检查、Docker DNS 解析和旧会话关闭。
- `redis/redis-node.conf.template`：Redis AOF/RDB、认证和复制公共配置。
- `redis/sentinel.conf.template`：quorum=2、认证、hostname 支持和可写状态文件模板。
- `.env.example`：非 Secret 字段清单和保守保护默认值。

## Secret 与配置准备

1. Redis 密码必须来自仓库外的 Secret file，通过 Compose `secrets` 挂载为 `/run/secrets/redis_password`。
2. Secret 至少 32 位，只允许 `A-Z`、`a-z`、`0-9`、`.`、`_`、`-`；该限制使 Redis、Sentinel 和 HAProxy 模板替换无需弱转义或把 secret 放进命令行参数。
3. 不得把 Redis 密码、HMAC secret、真实 `.env` 或生产数据写入仓库。
4. HMAC current secret/version 通过仓库外权限受控的 env file 注入；current secret 少于 32 字节时网关返回 503。
5. `REDIS_PASSWORD_FILE`、`UNAAPI_INTERNAL_NETWORK` 和 HMAC current 字段为空时，Compose 配置应拒绝展开。
6. Sentinel 的 `/sentinel-state/sentinel.conf` 必须可写并使用独立持久卷，因为 Sentinel 会重写运行状态。密码轮换必须是单独受控操作，保证持久化 Sentinel 配置、Redis、HAProxy 和 gateway 同批更新，不得只替换 Secret file 后直接重启部分服务。

建议把 `.env.example` 复制到仓库外的受控路径，并在未来获得授权后使用显式 `--env-file`。本轮没有生成或写入真实 Secret。

## 网络边界

- Redis 6379 和 Sentinel 26379 不发布主机端口，只存在于 `gateway_backend` internal network。
- HAProxy Redis 稳定端点只绑定宿主机 `127.0.0.1:${UNA_REDIS_PROXY_BIND_PORT}`；容器内 gateway 使用 `haproxy:6379`。
- Gateway 只绑定宿主机 `127.0.0.1:${UNA_GATEWAY_BIND_PORT}`，不得直接开放公网。若入口代理会覆盖并清洗 `X-Real-IP`，才可设置 `UNA_GATEWAY_TRUST_PROXY_CLIENT_IP=true`；否则保持 false，防止客户端伪造 IP 绕过保护。
- `unaapi_internal` 是外部 Docker network，必须能解析内部 `newapi:3000`；模板不创建、不修改该上游服务。
- 没有 HAProxy stats/admin 公网端口。

## 缓存 ready/epoch 发布门

网关每次鉴权仍只有一次 `EVALSHA` 主路径，但脚本会在同一调用内先检查：

- `REDIS_GATEWAY_READY_KEY`：类型必须是 string，值必须等于 `REDIS_GATEWAY_READY_VALUE`；
- `REDIS_GATEWAY_EPOCH_KEY`：类型必须是 string，值必须是正整数。

缓存发布者的顺序必须是：

1. 全量重建前删除 ready key，使所有请求 fail-closed 为 503；
2. 构建并核对 API Key lookup、用户状态和钱包派生缓存；
3. 写入新的单调 epoch；
4. 最后写入 ready marker；
5. 只有完成以上步骤后，missing API Key 才能被解释为 401。

本模板不新增第二个缓存发布 owner。ready/epoch 的实际发布必须由现有 Business 派生缓存 owner 在后续获批切片中接入。

## 保守候选保护值

| 项目 | 默认值 |
|---|---:|
| 每 IP | 60 请求 / 60 秒 |
| 每 Key | 120 请求 / 60 秒 |
| 单实例全局并发 | 64 |
| 单 Key 并发 | 8 |
| 并发 Retry-After | 1 秒 |
| Redis connect/send/read | 100/100/200 ms |

这些值故意偏保守，只用于候选配置。**正式值必须由真实流量模型和 100/500/1000 并发压测决定。** 流式响应会长期占用并发计数，压测必须覆盖长连接、请求体大小、模型延迟分布和客户端取消。

## 固定失败语义

| 条件 | HTTP |
|---|---:|
| IP/Key 速率或全局/Key 并发超限 | 429 + `Retry-After` |
| 余额不大于 0.0000 | 402 |
| Redis connect/send/read、HAProxy 切主窗口、缓存缺失/损坏、ready/epoch 无效、NOSCRIPT 恢复失败 | 503 |
| 内部上游连接失败 | 502，固定中性 JSON |
| 内部上游超时 | 504，固定中性 JSON |
| 内部上游已返回的业务状态 | 原样透传 |

production Nginx 明确设置 `proxy_next_upstream off` 和 `proxy_next_upstream_tries 1`，禁止自动重试非幂等请求；同时关闭响应缓冲以保留流式响应。

## 未来运行门：当前全部未执行

只有再次通过三术明确授权后，才能在隔离版本目录和独立 Compose project 执行：

1. 静态配置门：镜像 provenance、Secret 权限、Compose 展开、OpenResty/Nginx、Redis、Sentinel、HAProxy 配置检查。
2. 数据 ready 门：空 Redis、ready 缺失、ready 损坏、epoch 缺失/损坏必须 503；完整发布后 missing Key 才是 401。
3. 压测门：100/500/1000 并发分别记录成功率、P50/P95/P99、Redis 时延、429/503、CPU、内存、连接池和流式取消释放。
4. 切主门：停止当前 master，确认 Sentinel quorum 切主，HAProxy 只指向新 master，旧连接被关闭，网关全程无 fail-open、无错误写 replica。
5. 故障注入门：`SCRIPT FLUSH`、connect/send/read timeout、缓存 wrong type/损坏、上游 connect/timeout/429/5xx、非幂等请求均按固定语义处理，NOSCRIPT 只在同连接重试一次。
6. 恢复门：重启 Redis/Sentinel/HAProxy/OpenResty 后验证持久数据、Sentinel 可写状态、脚本预加载重试和 ready 发布顺序。
7. 决策门：按数据确定最终限流、并发、Redis timeout、连接池和 P99 阈值；任一项无证据即保持 **No-Go**。

即使以上单机门通过，也只证明候选栈行为；三个 Sentinel 未分布独立故障域、活动版本未走版本目录 + `current` 切换、`nginx -t` 未通过或回滚方案未批准时，仍不得上线。
