> **文档状态（2026-10-31 盘点）**：前端工程技术参考（design-revalidate）；原文里的视觉母版和设计色系不自动成为新 UI 方案。2026-10-31 仅分类，实际设计权威须以最新批准的设计方向和实现分支为准。

# UnaAPI 前端工程边界

本文记录当前三端前端工程决策，不包含页面或视觉实现变更。产品与品牌决策仍以 `PROJECT_CONTEXT.md` 为准。

## 技术决策

- 官网、Console 和 Admin 使用 Next.js App Router、纯 CSS 与仓库内本地设计令牌。
- 当前不引入 Tailwind；新增界面应复用现有 token、布局和组件边界，避免形成第二套样式 owner。
- 模型与服务商图标优先使用仓库内素材，不依赖远程热链。
- 所有页面保持桌面端及 320px 以上移动端兼容，并满足键盘操作、焦点可见性和语义化标记要求。
- 不公开展示模型真实价格，不暴露 NewAPI 品牌、前端或管理端点。

## 源码入口

- 官网：`apps/site/app/page.tsx`；静态产物由 `pnpm run build:site` 生成到 `apps/site/out/`，不得直接编辑产物。
- Console：`apps/console/app/`。
- Admin：`apps/admin/app/`。
- 现役设计参考：[`docs/design/design-reference.html`](design/design-reference.html)。
- CSS 字面量一致性门：`scripts/check-css-parity.py --check`。

历史设计材料若已迁移到 `docs/archive/`，只用于追溯，不应重新成为实现依据。
