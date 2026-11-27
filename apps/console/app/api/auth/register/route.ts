import { NextRequest } from "next/server";
import { accessCookie, consoleJSON, forwardAuth, parseConsoleJSON, readTokens, refreshCookie, upstreamUnavailable } from "@/lib/auth-proxy";
import { registerSchema } from "@/lib/schemas";

export async function POST(request: NextRequest) {
  try {
    const parsed = await parseConsoleJSON(request, registerSchema); if ("response" in parsed) return parsed.response;
    const body = parsed.data;
    const { response, payload } = await forwardAuth("/api/v1/auth/register", body, request);
    if (!response.ok) return consoleJSON(payload, response.status);
    const tokens = readTokens(payload);
    if (!tokens) return consoleJSON({ code: "INVALID_UPSTREAM_RESPONSE", message: "认证服务响应缺少令牌" }, 502);
    const result = consoleJSON({ user: (payload as { user?: unknown }).user }, response.status);
    result.cookies.set("una_access", tokens.access_token, { ...accessCookie, maxAge: tokens.expires_in });
    result.cookies.set("una_refresh", tokens.refresh_token, refreshCookie);
    return result;
  } catch {
    return upstreamUnavailable("认证服务暂时不可用");
  }
}
