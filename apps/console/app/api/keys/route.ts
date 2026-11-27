import { NextRequest } from "next/server";
import { consoleJSON, forwardAuthorized, parseConsoleJSON, upstreamUnavailable } from "@/lib/auth-proxy";
import { createAPIKeySchema } from "@/lib/schemas";

export async function GET(request: NextRequest) {
  return forward(request, "GET");
}
export async function POST(request: NextRequest) {
  // 创建是变更操作且依赖 cookie 鉴权：parseConsoleJSON 先做同源校验，阻断跨站/同站
  // 第三方页面携带用户 cookie 伪造请求（CSRF），再做 content-type / 体积 / JSON 解析。
  const parsed = await parseConsoleJSON(request, createAPIKeySchema);
  if ("response" in parsed) return parsed.response;
  return forward(request, "POST", parsed.data);
}
async function forward(request: NextRequest, method: "GET" | "POST", body?: unknown) {
  const accessToken = request.cookies.get("una_access")?.value;
  if (!accessToken) return consoleJSON({ code: "INVALID_TOKEN", message: "登录已过期" }, 401);
  try {
    const { response, payload } = await forwardAuthorized("/api/v1/api-keys", method, accessToken, body, request);
    return consoleJSON(payload, response.status);
  } catch {
    return upstreamUnavailable("密钥服务暂时不可用");
  }
}
