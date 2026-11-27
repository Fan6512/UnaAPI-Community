import { fileURLToPath } from "node:url";

const workspaceRoot = fileURLToPath(new URL("../..", import.meta.url));

/** @type {import('next').NextConfig} */
const nextConfig = {
  output: "standalone",
  poweredByHeader: false,
  async headers() { return [{ source: "/r/:path*", headers: [{ key: "Referrer-Policy", value: "no-referrer" }, { key: "X-Robots-Tag", value: "noindex, nofollow, noarchive" }] }]; },
  // 固定 monorepo 根目录，确保 standalone 追踪不会误选用户目录中的其他 lockfile。
  outputFileTracingRoot: workspaceRoot,
};

export default nextConfig;
