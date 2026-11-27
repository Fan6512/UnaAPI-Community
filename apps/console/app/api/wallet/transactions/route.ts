import { NextRequest } from "next/server";
import { consoleJSON, forwardAuthorized, parseConsoleQuery, upstreamUnavailable, validatedUpstreamJSON } from "@/lib/auth-proxy";
import { cursorPageQuerySchema, walletTransactionsResponseSchema } from "@/lib/schemas";

export async function GET(request: NextRequest) {
  const accessToken = request.cookies.get("una_access")?.value;
  if (!accessToken) return consoleJSON({ code: "INVALID_TOKEN", message: "登录已过期" }, 401);
  const cursor = request.nextUrl.searchParams.get("cursor");
  if (cursor !== null && (cursor.length > 512 || !/^[A-Za-z0-9_-]+$/.test(cursor))) {
    return consoleJSON({ code: "INVALID_CURSOR", message: "分页游标无效" }, 400);
  }
  const parsed = parseConsoleQuery(request, cursorPageQuerySchema);
  if ("response" in parsed) return parsed.response;
  const query = new URLSearchParams();
  if (parsed.data.limit) query.set("limit", parsed.data.limit);
  if (parsed.data.cursor) query.set("cursor", parsed.data.cursor);
  try {
    const path = "/api/v1/wallet/transactions" + (query.size ? `?${query.toString()}` : "");
    const { response, payload } = await forwardAuthorized(path, "GET", accessToken, undefined, request);
    return validatedUpstreamJSON(response, payload, walletTransactionsResponseSchema, "账单流水服务返回了无效响应");
  } catch {
    return upstreamUnavailable("账单流水服务暂时不可用");
  }
}
