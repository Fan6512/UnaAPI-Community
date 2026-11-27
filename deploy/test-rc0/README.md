# TEST-RC0-CI

仅供 GitHub-hosted Ubuntu 24.04 临时 Runner；禁止在生产主机或本地 Windows 执行。工作流为 `.github/workflows/test-rc0-ci.yml`，推送独立 `codex/first-test-candidate-v2-20261015` 分支触发。普通重新推送或对该分支 dispatch/re-run 可重复验收；不要以 main 代替该分支。

运行时代码锁定 E-R8 测试 `2ee47e25e9b3274e420bb6e6f95284ca08d72e96`，证据基线 `c0608bf70df86188e98fa2fc51ec2c89b929ccf8`。新增提交只包含候选测试材料和 checkpoint，不修改 E 组业务源码。manifest、七补丁哈希、upstream 及最终 tree 都在 CI 复核。补丁重放提交时间可改变实际 HEAD，因此同时记录期望 fork commit、实际 replay HEAD 和一致 tree，不将重放 HEAD 冒充原 fork commit。

## 实际执行

`bash deploy/test-rc0/run.sh` 在 Runner 中构建现有 Business Dockerfile（内含独立 server、ordinary Worker），构建七补丁 NewAPI 后端，以及含现有 API Key 合同客户端的临时 runner。基础镜像解析到 digest 并记录；本地构建镜像记录 Image ID，未推 registry 则 RepoDigest 为空。镜像与二进制身份写入 artifact。

复用现有 PoC 的静态 Compose 和 `contract-test.sh`，不运行其 `run.sh`。新增 overlay 使用内部网络的 Fake provider；MySQL、三个 Redis、Business、ordinary Worker、NewAPI、客户端均不发布宿主端口，不挂生产文件，不注入部署密钥。邮件、微信及支付关闭；仅合成注册和临时凭据。

API Key 合同包括创建、首次领取、重复领取冲突、交付缓存恢复且 TTL 不延长、撤销、recover-only 404、409、410、待处理取消、Worker 重启、NewAPI 停机与重试。额外 Node 合同检查内部鉴权、Channel Mirror 重放/凭据版本与开关、真实 fork→Fake 普通/SSE、独立本地 request_id、Billing Logs 的 ID/用量/渠道关联，以及错误响应。

Channel Mirror 同时验证内部接口与真实 ordinary Worker：在合成 Business DB 初始化模型、渠道、加密凭据和 Outbox fixture，NewAPI 停机时确认 retry，恢复后确认同步版本和重复事件不新增渠道。该 fixture 不代替管理员生产者/SSRF 探测；SIGKILL 窗口仍未覆盖。保留正式安全校验。独立 fork 合同在 Worker 渠道验收失败后仍执行，最终只要任一失败便报告 BLOCKED。

## 状态与清理

`TEST_RC0_CI_PASS` 只说明本工作流明确执行的合同通过；联合作业与前端作业须同时成功，才能对外报该结论。单纯构建成功不算通过。任何合同、构建、清理失败均为 `TEST_RC0_CI_BLOCKED`。整体始终为 `UNAAPI_E_INTEGRATION_BLOCKED`。

完整 request→Billing ingest→settlement→Wallet 是 BLOCKED：本候选没有启动 Billing 进程，ordinary Worker 不能充当该组件。Playground/Gateway、Admin HTTP/MFA、真实邮件、真实支付及生产门禁未验证。Console/Admin 测试复用既有 Mock/组件测试，不等同真实后台全链路。

EXIT 无论成功失败均只对 `una-rc0-<run_id>-<attempt>` Compose project 执行 `down --volumes --remove-orphans` 并检查残留，Runner 销毁后临时文件消失。若调试中被强制终止，可在同一临时 Runner 以同一 env-file、两个 compose 文件及 project 执行相同 down 命令。重置方式为全新 Runner/run attempt，不重用数据库或原凭据。

artifact 只收集白名单 evidence 目录；原始 env、SQL、Key、缓存内容和 raw 日志不上传。先替换生成凭据和 raw-key canary，再处理日志及合同 JSON。失败反馈提交 run URL、测试 SHA、失败阶段/合同、脱敏错误、expected/actual 状态，不附凭据或完整请求正文。

后续候选若变更服务源码/迁移/七补丁，须建立新来源锁并重跑相关实际合同；仅前端变更重跑对应构建与交互测试，运行时变更仍需相关联合回归。基础镜像 digest 及 apt 安装版本以每次 artifact 为准；当前不声称跨运行镜像字节完全可复现。
