import { NextRequest, NextResponse } from "next/server";
import { forwardPublicOAuth, parseConsoleQuery, safeReturnPath } from "@/lib/auth-proxy";
import { wechatStartQuerySchema } from "@/lib/schemas";

export async function GET(request: NextRequest) {
  const parsed = parseConsoleQuery(request, wechatStartQuerySchema);
  if ("response" in parsed) return parsed.response;
  const query = new URLSearchParams(); query.set("return", safeReturnPath(parsed.data.return));
  const { response, payload } = await forwardPublicOAuth("/api/v1/auth/wechat/start", query, request);
  const oauthURL = payload && typeof payload === "object" && typeof (payload as { url?: unknown }).url === "string" ? (payload as { url: string }).url : null;
  if (!response.ok || !oauthURL) return NextResponse.json(payload, { status: response.status || 503, headers: { "Cache-Control": "no-store" } });
  return NextResponse.redirect(oauthURL);
}
