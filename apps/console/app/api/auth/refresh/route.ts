import { NextRequest } from "next/server";
import { accessCookie, clearAuthCookies, consoleJSON, forwardAuth, isSameOriginRequest, readTokens, refreshCookie, upstreamUnavailable } from "@/lib/auth-proxy";

export async function POST(request: NextRequest) {
  const refreshToken = request.cookies.get("una_refresh")?.value;
  if (!isSameOriginRequest(request)) return consoleJSON({ code: "INVALID_ORIGIN", message: "请求来源校验失败" }, 403);
  if (!refreshToken) return consoleJSON({ code: "UNAUTHENTICATED", message: "登录已过期" }, 401);
  try {
    const { response, payload } = await forwardAuth("/api/v1/auth/refresh", { refresh_token: refreshToken }, request);
    if (!response.ok) {
      const result = consoleJSON(payload, response.status);
      if (response.status === 401) clearAuthCookies(result);
      return result;
    }
    const tokens = readTokens(payload);
    if (!tokens) return consoleJSON({ code: "INVALID_UPSTREAM_RESPONSE", message: "认证服务响应缺少令牌" }, 502);
    const result = consoleJSON({ ok: true });
    result.cookies.set("una_access", tokens.access_token, { ...accessCookie, maxAge: tokens.expires_in });
    result.cookies.set("una_refresh", tokens.refresh_token, refreshCookie);
    return result;
  } catch {
    return upstreamUnavailable("认证服务暂时不可用");
  }
}
