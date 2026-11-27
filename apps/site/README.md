# UnaAPI 官网

`apps/site/` 是 UnaAPI 的公开官网，采用 Next.js 16 App Router 和静态导出，视觉方向为 Quiet Intelligence：深灰蓝、冷白和青色信号，面向国内开发者与技术决策者表达稳定、可追踪的 AI 基础设施能力。

## 入口与构建

- 首页源码：`apps/site/app/page.tsx`
- 全局样式：`apps/site/app/globals.css`
- 本地素材：`apps/site/public/brands/`、`apps/site/public/unaapi-logo.png`
- 法律页面：`apps/site/public/legal/*.html`
- 构建命令：`pnpm run build:site`
- 静态产物：`apps/site/out/`（构建生成、被 Git 忽略，不是源码）

```powershell
pnpm install
pnpm run dev:site
pnpm run build:site
```

`apps/site/app/`、`apps/site/public/` 和配置文件是源码输入；`apps/site/out/` 是由固定提交重新生成的静态输出。不要直接修改、提交或把 `out/` 当作源码归档输入。发布前应在候选服务器按固定提交执行 `pnpm run build:site`，再把新生成的产物复制到版本化官网目录并通过 `current` 软链接切换。

不要把官网与登录后的 Next.js 控制台合并。官网不调用业务 API，不承载用户认证；需要动态数据时必须先明确新的服务边界。

## 页面约束

- 保留 `/`、`#capabilities`、`#models`、`#docs` 和现有登录、注册、法律页面路径。
- 保持 Una 品牌独立，不暴露 new-api 品牌、前端或管理端点。
- 不公开展示模型真实价格，不宣传公开注册赠送余额。
- 模型和服务商图标优先使用仓库内已有本地素材。
- 保持桌面端和 320px 以上移动端可用，并尊重 `prefers-reduced-motion`。
