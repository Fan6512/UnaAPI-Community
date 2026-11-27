import { NextRequest } from "next/server";
import { consoleJSON, forwardAuthorized, upstreamUnavailable } from "@/lib/auth-proxy";

export async function GET(request: NextRequest) {
  const accessToken = request.cookies.get("una_access")?.value;
  if (!accessToken) return consoleJSON({ code: "INVALID_TOKEN", message: "登录已过期" }, 401);

  try {
    const { response, payload } = await forwardAuthorized("/api/v1/payments/methods", "GET", accessToken, undefined, request);
    return consoleJSON(payload, response.status);
  } catch {
    return upstreamUnavailable("支付服务暂时不可用");
  }
}
