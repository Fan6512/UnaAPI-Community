import { NextRequest } from "next/server";
import { consoleJSON, forwardAuthorized, isSameOriginRequest, upstreamUnavailable } from "@/lib/auth-proxy";

export async function GET(request: NextRequest, context: { params: Promise<{ id: string }> }) {
  return forwardWithId(request, context, "GET");
}
export async function DELETE(request: NextRequest, context: { params: Promise<{ id: string }> }) {
  // 吊销不可逆且依赖 cookie 鉴权：先做同源校验，阻断跨站伪造请求（CSRF）。
  // 这里不用 parseConsoleJSON——DELETE 无请求体，客户端也不发 content-type。
  if (!isSameOriginRequest(request)) {
    return consoleJSON({ code: "INVALID_ORIGIN", message: "请求来源校验失败" }, 403);
  }
  return forwardWithId(request, context, "DELETE");
}
async function forwardWithId(request: NextRequest, context: { params: Promise<{ id: string }> }, method: "GET" | "DELETE") {
  const accessToken = request.cookies.get("una_access")?.value;
  if (!accessToken) return consoleJSON({ code: "INVALID_TOKEN", message: "登录已过期" }, 401);
  const { id } = await context.params;
  if (!/^[a-f0-9]{32}$/.test(id)) return consoleJSON({ code: "VALIDATION_ERROR", message: "密钥标识不正确" }, 400);
  try {
    const { response, payload } = await forwardAuthorized(`/api/v1/api-keys/${id}`, method, accessToken, undefined, request);
    return consoleJSON(payload, response.status);
  } catch {
    return upstreamUnavailable("密钥服务暂时不可用");
  }
}
