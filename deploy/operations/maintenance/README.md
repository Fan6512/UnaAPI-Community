# UnaAPI 503 维护页（官方 Logo 版）

## 交付

- `unaapi-maintenance-503.html`：经用户确认的正式品牌 Logo 维护页，独立单文件，顶部白色横版 Logo、中央独立 App 图标、favicon 均内嵌 PNG。无外链、JavaScript 或业务容器依赖。
- `unaapi-503-server.inc`：用于 1Panel/OpenResty 的 **server 级** Nginx 错误页配置。**不主动开启维护**，仅在 Nginx 本身产生 503 时提供定制页面，保留 HTTP 503 状态码。
- `test_maintenance_page.py`：校验页面及两个内嵌官方品牌素材的 SHA-256，并核查配置不会截获上游错误。

## 在现有生产维护机制中启用（一次性接入）

当前 P2 已 `P2_RELEASED / CLOSED`。本 PR **只是源码与待安装的配置资产，不会触发维护、不修改生产路由**。实际生效仍需要授权运维人员在正式 SSH 通道恢复后完成以下一次性接入：

1. 先只读核对当前 www.unaapi.com 的 1Panel/OpenResty `nginx -T`，以及 `/www/sites/unaapi.com/payment-current/payment-maintenance.conf` 与现有未来维护模式用到的配置模板。确认生成 503 的是 Nginx `return 503`，并核查是否已有 `error_page 503`、专用 location 或不同的 503 安全语义，避免重复定义。
2. 将 HTML 以 `root:root`、只读模式（通常 `0644`）安装到 `/www/sites/unaapi.com/payment-current/unaapi-maintenance-503.html`；确认 **OpenResty 容器内部**能读取该绝对路径。如果实际 mount 不是此路径，请先按实测修改 `alias`。
3. 仅将 `unaapi-503-server.inc` **一次性**包含进实际的 `server {}` 上下文。不要用它替换现有维护围栏；不要修改现有正常路由；保持 `proxy_intercept_errors off`（上游 API 的 503 JSON 不应改写为 HTML）。
4. 在隔离端口/临时配置进行 Nginx 真实请求验收：正常路由 200 且不是维护页，维护 `return 503` 响应仍为 503 且带正式 Logo，内部页面路径不可直接访问；来自上游的 503 JSON 保持原格式。先做 `nginx -t` 并保存当前配置的安全备份/回退方案。
5. 只有确认热加载不会中断现有服务、且经批准后才进行一次配置热加载。再次验证官网、Console、Admin、`/v1/models` 401、无效支付回调 400，保持正常生产运行；**不得为测试而开启维护模式**。
6. 此后现有维护围栏发出 Nginx 503 时将自动显示本页面，解除围栏时正常显示业务页面。

**注意**：这个配置会替换 Nginx **自身生成**的 503 页面，不会替换代理后端的 503（未开 `proxy_intercept_errors`）。如果现场发现与其他主动安全围栏语义冲突，应将映射限定在维护路由，并以隔离环境验证后再接入。

## 本地验证

```sh
python3 -m unittest discover -s deploy/operations/maintenance -p 'test_*.py'
```

已在隔离 Nginx 配置下实测：正常页面 200、服务端维护 return 503 显示 Logo HTML 但仍为 503、代理上游 503 JSON 保留原格式、隐藏内部地址直接访问 404。此次只新增静态文件与文档，不修改已封存的 P2 代码、Profile、资金或路由。
