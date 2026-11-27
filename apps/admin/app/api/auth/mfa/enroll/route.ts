import { NextRequest } from "next/server";
import { adminJSON, forwardAdmin, parseAdminJSON, requestIdempotencyKey, upstreamUnavailable } from "@/lib/admin-proxy";
import { emptySchema } from "@/lib/schemas";

export async function POST(request: NextRequest) {
  const challengeToken = request.cookies.get("una_admin_challenge")?.value;
  if (!challengeToken) return adminJSON({ code: "INVALID_CHALLENGE", message: "登录验证已过期" }, 401);
  const parsed = await parseAdminJSON(request, emptySchema);
  if ("response" in parsed) return parsed.response;
  try {
    const { response, payload } = await forwardAdmin("/api/v1/admin/auth/mfa/enroll", "POST", request, {
      body: { challenge: challengeToken },
      idempotencyKey: requestIdempotencyKey(request),
    });
    if (!response.ok) return adminJSON(payload, response.status);
    if (!payload || typeof payload !== "object") return adminJSON({ code: "INVALID_UPSTREAM_RESPONSE", message: "MFA 服务响应无效" }, 502);
    const value = payload as { secret?: unknown; uri?: unknown };
    if (typeof value.secret !== "string" || typeof value.uri !== "string") return adminJSON({ code: "INVALID_UPSTREAM_RESPONSE", message: "MFA 服务响应无效" }, 502);
    return adminJSON({ secret: value.secret, uri: value.uri });
  } catch {
    return upstreamUnavailable();
  }
}
