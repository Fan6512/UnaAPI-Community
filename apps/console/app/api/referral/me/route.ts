import { NextRequest } from "next/server";
import { consoleJSON, forwardAuthorized, upstreamUnavailable, validatedUpstreamJSON } from "@/lib/auth-proxy";
import { referralOverviewResponseSchema } from "@/lib/schemas";

export async function GET(request: NextRequest) {
  const token = request.cookies.get("una_access")?.value;
  if (!token) return consoleJSON({ code: "INVALID_TOKEN", message: "登录已过期" }, 401);
  try {
    const { response, payload } = await forwardAuthorized("/api/v1/referral/me", "GET", token, undefined, request);
    return validatedUpstreamJSON(response, payload, referralOverviewResponseSchema, "邀请服务返回了无效响应");
  } catch {
    return upstreamUnavailable("邀请服务暂不可用");
  }
}
