import { NextRequest } from "next/server";
import { adminJSON, forwardAdmin, upstreamUnavailable } from "@/lib/admin-proxy";
import { readPrincipal } from "@/lib/admin-types";

export async function GET(request: NextRequest) {
  const accessToken = request.cookies.get("una_admin_access")?.value;
  if (!accessToken) return adminJSON({ code: "INVALID_ADMIN_SESSION", message: "管理会话已失效" }, 401);
  try {
    const { response, payload } = await forwardAdmin("/api/v1/admin/auth/me", "GET", request, { accessToken });
    if (!response.ok) return adminJSON(payload, response.status);
    const principal = payload && typeof payload === "object" ? readPrincipal((payload as { principal?: unknown }).principal) : null;
    if (!principal) return adminJSON({ code: "INVALID_UPSTREAM_RESPONSE", message: "认证服务响应无效" }, 502);
    return adminJSON({ principal });
  } catch {
    return upstreamUnavailable();
  }
}
