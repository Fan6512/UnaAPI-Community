> 2026-09-27 构建来源修订（优先于下方历史发布示例）：origin/main 是权威开发主干；部署必须使用明确批准的不可变提交与可追溯制品，移动分支名不是发布身份。codex/v1-release-candidate 仅为历史参考。原 Batch5.3 实现锚点为 b6083bba1aa012578086aae21090033f33f4377c；新一次性重建合同若修改源码，必须重新批准新提交并验证。此规则不授权部署或重建。当前计划见 docs/aegis/plans/2026-09-27-prelaunch-authorized-rebuild.md。

# UnaAPI Business / Console / Admin 发布

本目录用于备案前测试入口的版本化发布。活动入口仅为 `http://192.0.2.10:8080`，不得启用 UnaAPI 管理域名或 HTTPS 管理域名。

## 安全边界

- Business API、NewAPI、MySQL、Redis 不发布宿主机端口。
- Console 仅绑定 `127.0.0.1:13000`；Admin 仅绑定 `127.0.0.1:14000`。
- Admin 唯一公网路径是 `http://192.0.2.10:8080/admin`；入口公开可达，但仍需 Admin 账号登录。
- 发布使用 `/opt/unaapi-business/releases/<release>` 与 `/opt/unaapi-business/current`。
- `nginx -t`、迁移、smoke 或端口审计任一步失败都会恢复旧容器和旧 Nginx 配置。
- 生产 Secret 位于 `/opt/unaapi-business/shared/secrets`，权限必须为 `0600`；脚本不会输出 Secret 明文。

## Smoke 发布门槛

迁移会包含 `0029_referral_default_rule_10pct.sql`：在没有自定义 active 规则时建立初始邀请返利规则，邀请人与代理返利均为 10%（1000 bps）；历史默认规则 `ref-20260805-001` 的 active 记录也会被一次性校正为 10%。已有其他 active 自定义规则不会被覆盖。部署后应通过 Console 邀请概览确认 `current_rule` 非空。

发布脚本会在 `current` 切换前通过 Compose `smoke` profile 执行 `smoke.sh`。它验证 Business health、NewAPI status、Console/Admin 登录页、匿名 Admin 拒绝、已有用户登录、API Key 创建/Worker 交付/一次性领取/撤销，以及首次管理员 bootstrap 的强制改密阶段。`smoke.log`、`smoke-result.json` 和 checksums 写入 release `evidence/`；退出非零会恢复旧容器和 Nginx，`current` 不切换。

### 改价与模型发布操作约束

- 当前价格按 ingest 入账时刻读取，改价立即生效，包含尚未入账的在途请求；已写入 request log 的价格快照不会被回溯重算。若要避免改价窗口，依次执行 `serving=false` → 在 Admin 水位卡片查看“已处理至”并与相关 NewAPI 日志边界核对 → 改价 → `serving=true`。
- 模型发布不是单事务：先写入 `candidate` 再提升为 `enabled`。发布后必须确认状态为 `enabled`；若中途退出导致停在 `candidate`，修复依赖后使用完全相同的请求体和同一个 `X-Idempotency-Key` 重发，不直接修改数据库。详见 `docs/api/model-admin-publication.md`。

发布前必须在 `/opt/unaapi-business/shared/secrets/` 提供以下权限为 `0600` 的既有测试账号文件：

```text
smoke-user-email
smoke-user-password
```

该账号仅用于发布 smoke，不能是管理员账号，也不能使用真实用户账户。自动 smoke 不发送邮件验证码，避免无人工确认的真实邮件；注册验证码与密码重置邮件的真实 E2E 仍在批准的发布后窗口通过 `deploy/business-initial/auth-email-smoke.sh` 执行，并将脱敏结果写入 evidence。

可在隔离环境执行以下静态门槛检查：

```bash
bash deploy/business-initial/test-release-smoke-gate.sh
```

## 渠道目标策略

`ADMIN_CHANNEL_ALLOWED_HOSTS` 是可选的逗号分隔域名白名单。设为非空值时，管理端只能创建目标主机命中的渠道；设为空时，可创建任意公网 HTTPS 渠道。无论该变量是否为空，Business API 都会拒绝 HTTP、非标准端口、带用户凭据/查询串/片段的 URL、重定向，以及解析到私网、回环、链路本地或保留地址的目标。

渠道 Base URL 只填写协议、主机和可选基础路径，不填写具体接口动作。例如中国移动填写 `https://zhenze-huhehaote.cmecloud.cn`，不要填写 `/v1/chat/completions`。凭据只能通过 Admin 管理端写入，禁止写入 `compose.env`、Git、文档或日志。

## 换服务器或重建

发布使用单独批准的固定已推送提交生成 `git archive`，核验该提交及制品哈希；开发主干为 `origin/main`，历史分支不自动获得发布资格；不得把开发工作树、未提交文件或早期专项分支直接打包到新服务器。业务源码归档不包含官网生成目录 `apps/site/out/`；官网产物必须由固定提交在候选服务器重新执行 `pnpm run build:site` 生成，并单独进入官网版本目录。

迁移已有业务栈时，MySQL 数据和 `/opt/unaapi-business/shared/secrets` 是同一恢复单元。先完成加密备份并在新服务器验证可恢复，再切换入口：仅空部署会创建新的数据库状态；遗漏 `admin-mfa-keyring.json` 等 keyring 会使已有 MFA 密钥信封无法解密。禁止把 Secret、数据库备份或 Docker volume 打进 Git、归档、普通网盘或聊天记录。

国内服务器下载较慢时，候选依赖安装可在受控临时环境使用 `https://registry.npmmirror.com`，Node.js 二进制可从 `https://npmmirror.com/mirrors/node/` 获取；每次必须记录实际下载源、版本和 SHA-256，并继续执行 `pnpm install --frozen-lockfile`。Docker 镜像只允许使用已配置且可审计的 Registry mirror，按固定 tag/digest 校验，不将 Registry 凭据写入 `compose.env`、Git、日志或证据。

新服务器最小顺序：

1. 安装 Docker Compose、Nginx、OpenSSH 与 Git，限制防火墙只保留备案前必需的 `22/tcp` 和 `8080/tcp`；Business API、NewAPI、MySQL、Redis 不开放宿主机端口。
2. 配置新的专用 SSH 部署公钥；旧服务器确认下线后撤销旧公钥，并更换 root 密码。
3. 通过受控的加密通道恢复 MySQL 数据和 `shared/secrets`，再在隔离状态下核验数据库、keyring、邮件凭据、`smoke-user-email`/`smoke-user-password` 和文件权限。首次空环境必须预先提供安装脚本要求的 SES 与 smoke 配置文件，脚本才会生成其余本机 Secret。
4. 在本机检出候选线的固定提交，生成 UnaAPI 源码归档和受控 NewAPI Git bundle，上传两者及同一提交的 `install-release.sh`，然后运行版本化发布脚本。完整四参数命令见“发布输入与命令”。发布成功前不得移动 DNS、域名、负载均衡或旧服务器入口。
5. 仅在 `nginx -t`、迁移、smoke、端口审计、`current` 软链接和 `http://<新服务器IP>:8080/admin` 全部通过后，按单独的切流计划改变入口；保留旧服务器与可回滚版本直到人工验收结束。

当前管理员 `admin@unaapi.com` 已完成离线恢复后的密码修改与 MFA 重新绑定。换服务器时必须同时恢复数据库和 `shared/secrets/admin-mfa-keyring.json`，并在切换后以既有 MFA 完成一次登录验证；恢复码仅由管理员本人离线保管。

## 发布输入与命令

`install-release.sh` 固定接收四个位置参数：

```text
<release> <unaapi-source.tar.gz> <40位候选提交哈希> <newapi-git.bundle>
```

第四个参数是 Git bundle 或本地 Git 仓库，不能是普通 tar.gz 源码归档。当前固定 NewAPI 基线为 `QuantumNous/new-api@7c28993f6bd9e92616f3f578212577f8b7c40b45`；批准 artifact 文件名为 `new-api-7c28993f.bundle`，SHA-256 必须为：

```text
8d36724f3a860c9c04a1e8976507b86c4b5ef9bc9eaeb60c8bde6d19e047a87e
```

生成或刷新 bundle 仅能在受控构建机进行。先从固定上游提交创建 Git bundle，再执行 SHA-256、clone 和提交核对：

```bash
workdir=$(mktemp -d)
git clone https://github.com/QuantumNous/new-api.git "$workdir/new-api-source"
git -C "$workdir/new-api-source" checkout --detach 7c28993f6bd9e92616f3f578212577f8b7c40b45
git -C "$workdir/new-api-source" bundle create "$workdir/new-api-7c28993f.bundle" HEAD
sha256sum "$workdir/new-api-7c28993f.bundle"
git clone "$workdir/new-api-7c28993f.bundle" "$workdir/new-api-bundle-verify"
git -C "$workdir/new-api-bundle-verify" rev-parse HEAD
```

输出必须分别等于上述 SHA-256 与 `7c28993f6bd9e92616f3f578212577f8b7c40b45`。若 hash 不一致，停止发布；不得修改脚本内固定 hash 或用 `--no-frozen-lockfile`、普通 tar.gz 替代。将新 artifact 纳入审批并更新发布基线后，才能调整固定 hash。

在 Windows PowerShell 中从干净候选提交打包并上传：

```powershell
$release = Get-Date -Format yyyyMMdd-HHmmss
$commit = git rev-parse HEAD
git diff --quiet
git archive --format=tar.gz --output "C:\tmp\unaapi-business-$release.tar.gz" $commit
Get-FileHash "C:\tmp\new-api-7c28993f.bundle" -Algorithm SHA256
scp -i "$HOME\.ssh\unaapi_deploy_ed25519" `
  "C:\tmp\unaapi-business-$release.tar.gz" `
  "C:\tmp\new-api-7c28993f.bundle" `
  "deploy\business-initial\install-release.sh" `
  root@192.0.2.10:/tmp/
ssh -i "$HOME\.ssh\unaapi_deploy_ed25519" root@192.0.2.10 `
  "bash /tmp/install-release.sh $release /tmp/unaapi-business-$release.tar.gz $commit /tmp/new-api-7c28993f.bundle"
```

脚本在创建 release 目录前校验四个参数、bundle SHA-256 和 Git 可克隆性；随后仍会 checkout 固定 NewAPI 提交。发布前可在服务器执行以下只读输入验收。第五个参数仅用于验收，正常发布不得附带它：

```bash
bash /tmp/install-release.sh <release> /tmp/unaapi-business-<release>.tar.gz <40位提交哈希> /tmp/new-api-7c28993f.bundle --verify-inputs
```

预期输出 `UNAAPI_RELEASE_INPUTS_PASS`；该模式不创建 release、不读取 Secret、不启动容器或修改 Nginx。可在隔离环境运行 `bash deploy/business-initial/test-install-release-inputs.sh` 验证旧三参数命令会被拒绝，以及 Git bundle 的离线 clone 契约。

## 首个管理员 bootstrap

首次启用 Admin 时，在本机生成两个受限文件：管理员邮箱和至少 16 位的随机初始密码。通过 SCP 将副本上传为一次性服务器输入，再以环境变量传入发布脚本：

```bash
ADMIN_BOOTSTRAP_EMAIL_FILE=/tmp/unaapi-admin-email \
ADMIN_BOOTSTRAP_PASSWORD_FILE=/tmp/unaapi-admin-password \
  bash /tmp/install-release.sh <release> /tmp/unaapi-business-<release>.tar.gz <40位提交哈希> /tmp/new-api-7c28993f.bundle
```

发布脚本在数据库没有管理员时创建首个管理员；若生产库仅有一个同邮箱的遗留 active admin，则通过显式 `ADMIN_BOOTSTRAP_ADOPT_EXISTING=true` 执行受限接管。接管会推进 `token_version`、清理未启用的 MFA 残留、设置 `must_change_password=true` 并写系统审计；邮箱不匹配、存在多个 active admin 或已有 pending/active MFA 时一律拒绝。验证初始密码可进入 `password_change` 阶段后，服务器端邮箱和密码明文文件立即销毁；本机初始密码文件保留到用户完成首次登录，且不得提交到 Git、写入聊天或普通日志。

首次登录顺序：

1. 打开 `http://192.0.2.10:8080/admin`。
2. 使用管理员邮箱和本机初始密码文件中的密码登录。
3. 按页面要求设置新的高强度密码。
4. 绑定 TOTP，并安全保存一次性恢复码。
5. 确认可再次登录后，安全删除本机初始密码文件。

## 遗失管理员密码的离线恢复

仅当现有 `admin@unaapi.com` 密码遗失且 active MFA 无法完成时，由服务器 root 在**已发布且当前生效**的版本目录中执行恢复。该命令不提供 HTTP 接口、不重启任何服务容器，也不允许直接修改数据库。它会原子重置密码、递增 `token_version`、强制下次登录改密，并删除该账户已有的 MFA 凭据和恢复码。

恢复会不可逆地废止旧 MFA 与恢复码。运行前必须取得针对目标邮箱和服务器的明确授权。在本机创建四个权限为 `0600` 的临时文件（邮箱、新密码、确认内容、恢复理由），上传到服务器 `/tmp`；确认文件内容必须严格为：

```text
UNAAPI_ADMIN_OFFLINE_RECOVERY_V1=admin@unaapi.com
```

在服务器运行当前版本自带的包装脚本：

```bash
bash /opt/unaapi-business/current/repo/deploy/business-initial/recover-admin.sh \
  /opt/unaapi-business/current \
  /tmp/unaapi-admin-email \
  /tmp/unaapi-admin-password \
  /tmp/unaapi-admin-confirmation \
  /tmp/unaapi-admin-reason
```

脚本只接受 `/tmp` 中的输入，并在退出时删除它们；成功日志只输出不透明账户 ID。随后立刻从 `http://192.0.2.10:8080/admin` 登录，完成强制改密、重新绑定 TOTP 和保存新的恢复码。确认新 MFA 可用后删除本机密码文件。可用 `audit_logs` 中的 `admin.offline_recovery` 记录、`token_version` 增加以及 MFA/恢复码行数归零验证恢复结果；查询时不得输出密码、MFA secret 或恢复码。

## 发布后最小验证

```bash
nginx -t
systemctl is-active nginx
readlink -f /opt/unaapi-business/current
docker compose -p unaapi-business --env-file /opt/unaapi-business/current/compose.env \
  -f /opt/unaapi-business/current/repo/deploy/business-initial/docker-compose.yml ps
curl -I http://127.0.0.1:13000/login
curl -I http://127.0.0.1:14000/admin/login
curl -I http://127.0.0.1:8080/admin/
```

最后一条匿名请求应能到达 Admin 登录页；未登录用户仍不能访问受保护的管理页面或管理 API。

## 微信登录生产配置与验收

微信登录启用前，先在仓库外的 `compose.env` 显式核对以下 Business API 配置。不得把真实 AppSecret、回调 code、OAuth state 或 Redis 内容写入命令输出、证据或仓库。

```text
APP_ENV=production
AUTH_STORE=mysql-redis
WECHAT_LOGIN_ENABLED=false
NEXT_PUBLIC_WECHAT_LOGIN_ENABLED=false
```

- `AUTH_STORE` 的程序默认值是 `mysql-redis`，缺少持久化配置会启动失败；`APP_ENV=production` 与 `AUTH_STORE=mysql-redis` 仍必须在发布配置中显式钉死。生产禁止 `AUTH_STORE=memory`，本地内存模式必须显式声明。
- 真实微信开放前保持 `WECHAT_LOGIN_ENABLED=false`；此时 Console 点击微信入口仅显示“微信登录正在准备中，暂未上线”，服务端 start/callback 返回不可用。
- `WECHAT_LOGIN_ENABLED`（Business）与 `NEXT_PUBLIC_WECHAT_LOGIN_ENABLED`（Console 构建期）必须成对保持相同值；只开前端会出现按钮可用但服务端必失败，只开后端则用户看不到入口。
- 获得并完成 AppID/AppSecret、回调白名单、隐私合规和真实回调 E2E 验收后，才可同时将两个开关设为 `true`，并从受控 Secret 注入 `WECHAT_APP_ID`、`WECHAT_APP_SECRET`、`WECHAT_REDIRECT_URI`。
- 启用后在隔离候选环境完成：发起扫码后确认 Redis 出现短 TTL state；回调成功后该 state 立即无法再次消费；重启 Business API 后未消费 state 仍能完成回调；缺少 `unionid` 的回调稳定返回 `WECHAT_UNIONID_REQUIRED`。不得通过打印 state、code、unionid 或 Redis value 取证。
- 邮箱绑定当前不是充值服务端门禁；后续前端在首次充值前展示账户恢复风险提示，提示不阻断充值。

## 公开上线前业务门槛

- 微信首次登录账号的邮箱/密码恢复能力：封闭 Beta 仍按风险提示但不阻断；转公开上线前必须完成产品决策，并验证服务端在指定价值动作上强制要求可恢复账号，不能只依赖前端提示。
- 邀请返利：核对 MySQL 中存在当前时点有效的 active rule，并由产品负责人书面确认普通用户与代理 BPS；迁移中的 `500/1000 BPS` 只是技术 seed。缺少规则时邀请计提会以 `ErrNoActiveRule` 失败。
- 高额提现：当前 `second_confirmation` 表示同一管理员可在请求中显式二次确认，代码没有“不同操作人”约束，单管理员不会因此静态自锁。公开上线前仍须用唯一管理员账号真实跑一笔达到 `manual_review_threshold` 的审批和标记支付 E2E，确认 UI、审计和恢复流程。
- 模型发布：确认结果为 `enabled`；若卡在 `candidate`，按 `docs/api/model-admin-publication.md` 使用同一请求体和同一幂等键重发，不直接改库。
- 模型观察/自动下架：只有 reconciliation 报表可可靠按模型归因后才能开工；当前保持关闭。

### 高额提现单管理员验证步骤

该步骤仅在隔离候选环境或取得单独生产授权后执行。默认规则的 `manual_review_threshold=0` 不会触发二次确认；验证前应通过正式返利规则管理入口创建并启用一条非零阈值规则，不直接改数据库。测试金额必须达到阈值，并使用脱敏收款资料和非真实转账证明。

1. 使用唯一管理员账号提交一次未带 `second_confirmation` 的审批，预期请求被拒绝且提现状态仍为待审核。
2. 使用同一管理员账号带 `second_confirmation=true` 重试审批，预期进入已批准，并记录 `second_confirmation_by`、`second_confirmation_at` 和审批审计。
3. 标记支付时重复上述负向与正向检查：缺少确认必须失败，显式确认后才可进入已支付。
4. 核对冻结佣金只在标记支付成功后转入已支付金额；失败重试不得重复扣减。
5. 证据只记录不透明请求 ID、状态、时间和脱敏审计摘要，不记录真实姓名、账号、凭据或完整转账流水。

仓库回归 `TestSingleAdminCanExplicitlyConfirmHighValueWithdrawal` 覆盖同一 actor 的正负路径，但不能替代候选环境的 HTTP、MySQL、审计和人工流程验收。

## 中国移动 PoC 计费闭环

真实上游请求必须同时留存四类证据：Gateway 200 与 usage、NewAPI `type=2` 日志、Business `request_logs`、钱包/事务与对账结果。NewAPI 渠道实际 ID 必须和 Business 映射一致；渠道不一致只能进入 hold，禁止手工插入请求日志或交易。

NewAPI 存储 `una-*`，外部/Gateway/Business 使用 `sk-una-*`；Gateway、Worker、Business API 和 NewAPI 必须使用同一候选镜像契约。低于钱包最小单位的成本可按结算规则记为 `is_billed=1` 且不产生消费交易，但对账必须无 critical finding；重复 ingest/settlement 必须保持一条 request log 和至多一条消费交易。

Windows PowerShell 通过 SSH 执行脚本时统一使用 LF（必要时 `tr -d '\r'`）；临时凭据文件权限为 `0600`，并用 `trap` 在退出时删除。

## 历史渠道接管配置

仅 Business API 透传 `CHANNEL_ADOPTION_NEWAPI_SCHEMA`，默认空值保持接管关闭。生产接管获准后，在实际生效的 Compose 环境中显式配置 `CHANNEL_ADOPTION_NEWAPI_SCHEMA=new_api`，并核对 override 未覆盖该值；不要加入 Worker 共用环境锚点。

接管前不得修改历史渠道配置、凭据或 Mapping。Business API 的同实例数据库账号须对 `new_api.channels`、`new_api.una_channel_mirrors`、`new_api.abilities` 具有 SELECT，并在隔离目标验证现有 `FOR SHARE` 锁定读取可用；不授予远端 INSERT/UPDATE/DELETE。此配置不授权迁移、部署或生产接管。
