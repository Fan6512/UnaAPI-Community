import { NextRequest } from "next/server";
import { consoleJSON, forwardAuthorized, parseConsoleQuery, upstreamUnavailable, validatedUpstreamJSON } from "@/lib/auth-proxy";
import { cursorPageQuerySchema, dailySettlementsResponseSchema } from "@/lib/schemas";

export async function GET(request: NextRequest) {
  const token = request.cookies.get("una_access")?.value;
  if (!token) return consoleJSON({ code: "INVALID_TOKEN", message: "登录已过期" }, 401);
  const cursor = request.nextUrl.searchParams.get("cursor");
  if (cursor !== null && (cursor.length > 512 || !/^[A-Za-z0-9_-]+$/.test(cursor))) {
    return consoleJSON({ code: "INVALID_CURSOR", message: "分页游标无效" }, 400);
  }
  const parsed = parseConsoleQuery(request, cursorPageQuerySchema);
  if ("response" in parsed) return parsed.response;
  const query = new URLSearchParams(parsed.data);
  try {
    const path = "/api/v1/referral/daily-settlements" + (query.size ? `?${query}` : "");
    const { response, payload } = await forwardAuthorized(path, "GET", token, undefined, request);
    return validatedUpstreamJSON(response, payload, dailySettlementsResponseSchema, "返利日结服务返回了无效响应");
  } catch {
    return upstreamUnavailable("返利日结服务暂不可用");
  }
}
