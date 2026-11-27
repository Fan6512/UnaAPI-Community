# apps 目录说明

## 前端地图

| 目录 | 作用 | 技术栈 | 入口 |
| --- | --- | --- | --- |
| `apps/site/` | 公开官网、法律页面和本地品牌素材 | Next.js 16 App Router，静态导出 | `apps/site/app/page.tsx` |
| `apps/console/` | UnaAPI 自研用户控制台 | Next.js 16 App Router | `apps/console/app/` |
| `apps/admin/` | UnaAPI 独立管理控制平面 | Next.js 16 App Router | `apps/admin/app/` |

## 官网本地预览

```powershell
pnpm install
pnpm run dev:site
```

官网使用 `output: "export"`，构建产物位于 `apps/site/out/`。生产部署时应将 `out/` 内容发布到版本目录，并通过 `current` 软链接切换。

## 官网文件职责

- `apps/site/app/page.tsx`：官网首页源码和页面信息架构。
- `apps/site/app/globals.css`：Quiet Intelligence 官网视觉 Token、响应式布局和动效。
- `apps/site/public/brands/`：本地模型与服务商图标。
- `apps/site/public/legal/`：法律页面，保持 `/legal/*.html` 路径。
- `apps/site/public/unaapi-logo.png`：官网 Logo。

## 约束

- 官网和控制台保持独立部署，不混入认证、业务 API 或管理端点。
- 不公开展示模型真实价格，不宣传公开注册赠送余额。
- 模型与服务商图标优先使用仓库内已有本地素材，不依赖远程热链。
- 保持桌面端和 320px 以上移动端兼容。
- 不向用户暴露 new-api 品牌、前端或管理端点。
