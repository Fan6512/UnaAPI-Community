import { NextRequest } from "next/server";
import { clearAuthCookies, consoleJSON, forwardAuth, isSameOriginRequest } from "@/lib/auth-proxy";

export async function POST(request: NextRequest) {
  if (!isSameOriginRequest(request)) return consoleJSON({ code: "INVALID_ORIGIN", message: "请求来源校验失败" }, 403);
  const refreshToken = request.cookies.get("una_refresh")?.value;
  if (refreshToken) {
    try { await forwardAuth("/api/v1/auth/logout", { refresh_token: refreshToken }, request); } catch { /* local logout still succeeds */ }
  }
  const result = consoleJSON({ ok: true });
  clearAuthCookies(result);
  return result;
}
