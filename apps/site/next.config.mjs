import { fileURLToPath } from "node:url";

const workspaceRoot = fileURLToPath(new URL("../..", import.meta.url));

/** @type {import("next").NextConfig} */
const nextConfig = {
  // 官网保持纯静态导出，避免将业务 API 和认证边界引入公开站点。
  output: "export",
  // 隔离官网与用户控制台的 Next.js 静态资源，避免共享 /_next/ 发生哈希文件冲突。
  assetPrefix: "/site-assets",
  trailingSlash: true,
  images: {
    unoptimized: true,
  },
  poweredByHeader: false,
  // 固定 monorepo 根目录，避免被用户目录中的其他 lockfile 误导。
  outputFileTracingRoot: workspaceRoot,
};

export default nextConfig;
