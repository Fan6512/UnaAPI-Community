import { NextRequest } from "next/server";
import { adminJSON, clearAdminCookies, forwardAdmin, parseAdminJSON, requestIdempotencyKey, setAdminTokens, upstreamUnavailable } from "@/lib/admin-proxy";
import { readTokenPair } from "@/lib/admin-types";
import { emptySchema } from "@/lib/schemas";

export async function POST(request: NextRequest) {
  const refreshToken = request.cookies.get("una_admin_refresh")?.value;
  if (!refreshToken) return adminJSON({ code: "INVALID_ADMIN_SESSION", message: "管理会话已失效" }, 401);
  const parsed = await parseAdminJSON(request, emptySchema);
  if ("response" in parsed) return parsed.response;
  try {
    const { response, payload } = await forwardAdmin("/api/v1/admin/auth/refresh", "POST", request, {
      body: { refresh_token: refreshToken },
      idempotencyKey: requestIdempotencyKey(request),
    });
    if (!response.ok) {
      const result = adminJSON(payload, response.status);
      if (response.status === 401) clearAdminCookies(result);
      return result;
    }
    const tokens = readTokenPair(payload);
    if (!tokens) return adminJSON({ code: "INVALID_UPSTREAM_RESPONSE", message: "认证服务响应无效" }, 502);
    const result = adminJSON({ principal: tokens.principal });
    setAdminTokens(result, tokens);
    return result;
  } catch {
    return upstreamUnavailable();
  }
}
