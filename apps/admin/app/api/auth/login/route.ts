import { NextRequest } from "next/server";
import { adminJSON, forwardAdmin, parseAdminJSON, requestIdempotencyKey, setAdminChallenge, upstreamUnavailable } from "@/lib/admin-proxy";
import { readChallenge } from "@/lib/admin-types";
import { loginSchema } from "@/lib/schemas";

export async function POST(request: NextRequest) {
  const parsed = await parseAdminJSON(request, loginSchema);
  if ("response" in parsed) return parsed.response;
  try {
    const { response, payload } = await forwardAdmin("/api/v1/admin/auth/login", "POST", request, {
      body: parsed.data,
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
