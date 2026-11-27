import { NextRequest, NextResponse } from "next/server";
import { accessCookie, clearAuthCookies, consoleJSON, forwardPublicOAuth, parseConsoleQuery, readTokens, refreshCookie, safeReturnPath } from "@/lib/auth-proxy";
import { wechatCallbackQuerySchema } from "@/lib/schemas";

export async function GET(request: NextRequest) {
  const parsed = parseConsoleQuery(request, wechatCallbackQuerySchema);
  if ("response" in parsed) return parsed.response;
  const query = new URLSearchParams({ code: parsed.data.code, state: parsed.data.state });
  if (parsed.data.return) query.set("return", parsed.data.return);
  const { response, payload } = await forwardPublicOAuth("/api/v1/auth/wechat/callback", query, request);
  if (!response.ok) return consoleJSON(payload, response.status || 503);
  const tokens = readTokens((payload as { tokens?: unknown }).tokens);
  if (!tokens) return consoleJSON({ code: "INVALID_UPSTREAM_RESPONSE", message: "认证服务响应缺少令牌" }, 502);
  const result = NextResponse.redirect(new URL(safeReturnPath((payload as { return_path?: string }).return_path ?? null), request.url));
  clearAuthCookies(result);
  result.cookies.set("una_access", tokens.access_token, { ...accessCookie, maxAge: tokens.expires_in });
  result.cookies.set("una_refresh", tokens.refresh_token, refreshCookie);
  return result;
}
