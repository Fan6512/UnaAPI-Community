import { NextRequest } from "next/server";
import { accessCookie, adminJSON, forwardAdmin, parseAdminJSON, requestIdempotencyKey, upstreamUnavailable } from "@/lib/admin-proxy";
import { stepUpSchema } from "@/lib/schemas";

export async function POST(request: NextRequest) {
  const accessToken = request.cookies.get("una_admin_access")?.value;
  if (!accessToken) return adminJSON({ code: "INVALID_ADMIN_SESSION", message: "管理会话已失效" }, 401);
  const parsed = await parseAdminJSON(request, stepUpSchema);
  if ("response" in parsed) return parsed.response;
  try {
    const { response, payload } = await forwardAdmin("/api/v1/admin/auth/step-up", "POST", request, {
      body: { code: parsed.data.code },
      accessToken,
      idempotencyKey: requestIdempotencyKey(request),
    });
    if (!response.ok) return adminJSON(payload, response.status);
    if (!payload || typeof payload !== "object" || typeof (payload as { access_token?: unknown }).access_token !== "string") {
      return adminJSON({ code: "INVALID_UPSTREAM_RESPONSE", message: "认证服务响应无效" }, 502);
    }
    const value = payload as { access_token: string; expires_in?: unknown };
    const expiresIn = typeof value.expires_in === "number" && value.expires_in > 0 ? value.expires_in : 600;
    const result = adminJSON({ ok: true, expires_in: expiresIn });
    result.cookies.set("una_admin_access", value.access_token, { ...accessCookie, maxAge: expiresIn });
    return result;
  } catch {
    return upstreamUnavailable();
  }
}
