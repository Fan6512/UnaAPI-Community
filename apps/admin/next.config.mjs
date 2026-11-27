import { fileURLToPath } from "node:url";

const workspaceRoot = fileURLToPath(new URL("../..", import.meta.url));

/** @type {import('next').NextConfig} */
const nextConfig = {
  output: "standalone",
  basePath: "/admin",
  assetPrefix: "/admin-assets",
  poweredByHeader: false,
  outputFileTracingRoot: workspaceRoot,
};

export default nextConfig;
