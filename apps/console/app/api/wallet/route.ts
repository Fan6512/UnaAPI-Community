import { NextRequest } from "next/server";
import { consoleJSON, forwardAuthorized, upstreamUnavailable, validatedUpstreamJSON } from "@/lib/auth-proxy";
import { walletResponseSchema } from "@/lib/schemas";

export async function GET(request: NextRequest) {
  const accessToken = request.cookies.get("una_access")?.value;
  if (!accessToken) return consoleJSON({ code: "INVALID_TOKEN", message: "登录已过期" }, 401);
  try {
    const { response, payload } = await forwardAuthorized("/api/v1/wallet", "GET", accessToken, undefined, request);
    return validatedUpstreamJSON(response, payload, walletResponseSchema, "钱包服务返回了无效响应");
  } catch {
    return upstreamUnavailable("钱包服务暂时不可用");
  }
}
