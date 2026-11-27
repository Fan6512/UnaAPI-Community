import { NextRequest } from "next/server";
import { adminJSON, forwardAdmin, parseAdminJSON, requestIdempotencyKey, setAdminChallenge, upstreamUnavailable } from "@/lib/admin-proxy";
import { readChallenge } from "@/lib/admin-types";
import { initialPasswordSchema } from "@/lib/schemas";

export async function POST(request: NextRequest) {
  const challengeToken = request.cookies.get("una_admin_challenge")?.value;
  if (!challengeToken) return adminJSON({ code: "INVALID_CHALLENGE", message: "登录验证已过期" }, 401);
  const parsed = await parseAdminJSON(request, initialPasswordSchema);
  if ("response" in parsed) return parsed.response;
  try {
    const { response, payload } = await forwardAdmin("/api/v1/admin/auth/initial-password", "POST", request, {
      body: { challenge: challengeToken, password: parsed.data.password },
      idempotencyKey: requestIdempotencyKey(request),
    });
    if (!response.ok) return adminJSON(payload, response.status);
    const challenge = readChallenge(payload);
    if (!challenge) return adminJSON({ code: "INVALID_UPSTREAM_RESPONSE", message: "认证服务响应无效" }, 502);
    const result = adminJSON({ stage: challenge.stage, expires_in: challenge.expires_in });
    setAdminChallenge(result, challenge.challenge_token, challenge.expires_in);
    return result;
  } catch {
    return upstreamUnavailable();
  }
}
