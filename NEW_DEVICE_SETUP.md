# 开发环境

需要 Git、Node.js 24、pnpm 11.7.0、Go 1.25、Python 3.12+ 和 Docker Compose。具体版本以 package.json、go.mod 和锁文件为准。

```bash
corepack enable
pnpm install --frozen-lockfile
pnpm run dev:site
```

Console、Admin 与 Business API 的本地配置参考各目录的 .env.example。复制到本地忽略的环境文件，并自行生成认证密钥；示例值不可用于真实环境。数据库和 Redis 使用独立可丢弃实例，不连接生产数据。

```bash
pnpm run dev:console
pnpm run dev:admin
pnpm run typecheck:site
pnpm run typecheck:console
pnpm run typecheck:admin
pnpm test
cd services/business-api
go test ./... -count=1
```

需要数据库或 Redis 的用例可能在普通测试中跳过。真实资源门禁使用 scripts/ci/run-mysql-resource-tests.sh 和 scripts/ci/run-redis-resource-tests.sh，所需连接变量见脚本开头。仅对可丢弃测试实例运行。

官网通过 pnpm run build:site 生成 apps/site/out/。Console 和 Admin 分别使用 build:console、build:admin。固定镜像输入使用 deploy/business-initial/build-candidate.py；prepare 与 build 的参数以 --help 为准，接收端所需 inputs.json 摘要必须由可信导出端独立提供。

部署配置中的 PUBLIC_SITE_URL、镜像摘要、Secret 文件路径和端口由使用者提供。不要公开数据库、Redis 或内部管理端口。本文不包含任何真实主机、凭据或部署授权。
