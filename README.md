# UnaAPI

UnaAPI 是统一 AI API 接入与运营管理平台，提供用户控制台、API Key 管理、模型与渠道配置、钱包及计费能力。底层模型转发复用 NewAPI 后端，UnaAPI 独立提供业务、认证和用户界面。

## 项目结构

| 目录 | 职责 |
| --- | --- |
| `apps/site/` | 官网（Next.js 静态导出） |
| `apps/console/` | 用户控制台 |
| `apps/admin/` | 运营管理端 |
| `services/business-api/` | Go 业务 API、Worker 和数据库迁移 |
| `integrations/new-api/` | 固定上游与 Fork 集成、源码发行材料 |
| `deploy/` | Docker、网关及部署配置 |
| `scripts/` | 构建、验证及开发辅助工具 |

## 本地开发

使用 Node.js 24、pnpm 11.7.0（以根 package.json 为准）、Go 1.25 和 Docker Compose。

```bash
corepack enable
pnpm install --frozen-lockfile
pnpm run dev:site
# 或在独立终端运行 pnpm run dev:console / pnpm run dev:admin
```

Console 与 Admin 需要可访问的 Business API 和对应本地配置。参考各应用的 `.env.example`；不要将真实凭据写入 Git。后端本地配置见 `services/business-api/.env.example`。

## 测试与构建

```bash
pnpm test
pnpm run typecheck:site
pnpm run typecheck:console
pnpm run typecheck:admin
pnpm run build:site
pnpm run build:console
pnpm run build:admin
```

```bash
cd services/business-api
go test ./... -count=1
```

需要 MySQL、Redis 的资源测试使用 `scripts/ci/` 中的现有隔离测试入口。普通单元测试通过不等于真实数据库、端到端测试或发布验收通过。

官网静态产物位于 `apps/site/out/`，不应作为源码提交。

## 部署与依赖

从固定提交构建；使用环境配置管理数据库、认证、渠道和密钥。不要将 MySQL、Redis、内部 API 或 NewAPI 管理端口直接暴露公网。构建与部署分离，生产变更需具备备份、迁移验证和回滚方案。

NewAPI 的上游、Fork 提交、树及制品摘要以 `integrations/new-api/manifest.json` 为准。保留对应源码、修改清单及第三方许可证，不部署 NewAPI 前端。发行材料位于 `integrations/new-api/release/`。

## 源码预览与 NewAPI 对应源码

本仓库当前为 Source Preview，已验证主体 Go、MySQL/Redis 门禁及最小 Compose；社区候选 Fork/Gateway 镜像构建和完整联动仍未执行，不是完整部署验收。UnaAPI-Community 自有代码采用 AGPL-3.0-only。NewAPI 派生组件的原版权、许可证与修改说明见 `integrations/new-api/release/`。固定上游及 Fork 身份见 `integrations/new-api/manifest.json`。取得完整对应源码：从公开上游 https://github.com/QuantumNous/new-api.git 克隆固定上游提交，再用本仓库 `integrations/new-api/scripts/materialize.ps1 -Destination <new-directory>` 校验并物化所附 Git bundle，得到 manifest 指定的固定 Fork 源码。构建配方、修改清单及许可证位于 `integrations/new-api/release/`。发布二进制或提供网络服务时仍应按适用许可证提供完整对应源码。

## 公开导出与隐私治理

公开文件路径白名单、导出流程、隐私审查清单及自动门禁见 [公开导出与隐私治理规范](docs/governance/PUBLIC_EXPORT_POLICY.md)。新增或重命名跟踪文件必须同步更新精确路径白名单 `policies/public-export/allowlist.txt` 并通过 CI 检查；白名单不替代内容审查。

## 开发原则与许可证

环境准备见 [NEW_DEVICE_SETUP.md](NEW_DEVICE_SETUP.md)，产品边界见 [PROJECT_CONTEXT.md](PROJECT_CONTEXT.md)。

遵循 [AGENTS.md](AGENTS.md)：简单、正确、可维护；使用成熟工具；优先解决根因，保留必要的资金、认证、迁移和安全门禁。

第三方组件的许可证与署名见各组件的许可证文件。UnaAPI-Community 自有代码采用 [AGPL-3.0-only](LICENSE)。第三方组件仍适用各自的许可证、版权声明及对应源码提供义务。

如需与 AGPL 不兼容的专有或闭源使用条款，请在使用前申请单独的书面商业许可；AGPL 仍允许符合其条款的商业使用。申请范围、第三方组件排除项及联系方式见[商业授权说明](docs/governance/COMMERCIAL-LICENSING.md)。
