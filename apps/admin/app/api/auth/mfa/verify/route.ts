import { NextRequest } from "next/server";
import { adminJSON, clearAdminChallenge, forwardAdmin, parseAdminJSON, requestIdempotencyKey, setAdminTokens, upstreamUnavailable } from "@/lib/admin-proxy";
import { readTokenPair } from "@/lib/admin-types";
import { mfaCodeSchema } from "@/lib/schemas";

export async function POST(request: NextRequest) {
  const challengeToken = request.cookies.get("una_admin_challenge")?.value;
  if (!challengeToken) return adminJSON({ code: "INVALID_CHALLENGE", message: "登录验证已过期" }, 401);
  const parsed = await parseAdminJSON(request, mfaCodeSchema);
  if ("response" in parsed) return parsed.response;
  try {
    const { response, payload } = await forwardAdmin("/api/v1/admin/auth/mfa/verify", "POST", request, {
      body: { challenge: challengeToken, code: parsed.data.code, recovery: parsed.data.recovery },
      idempotencyKey: requestIdempotencyKey(request),
    });
    if (!response.ok) return adminJSON(payload, response.status);
    const tokens = readTokenPair(payload);
    if (!tokens) return adminJSON({ code: "INVALID_UPSTREAM_RESPONSE", message: "认证服务响应无效" }, 502);
    const result = adminJSON({ principal: tokens.principal });
    setAdminTokens(result, tokens);
    clearAdminChallenge(result);
    return result;
  } catch {
    return upstreamUnavailable();
  }
}
