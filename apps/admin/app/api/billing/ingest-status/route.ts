import { NextRequest } from "next/server";
import { adminJSON, forwardAdmin, upstreamUnavailable } from "@/lib/admin-proxy";

export async function GET(request: NextRequest) {
  const accessToken = request.cookies.get("una_admin_access")?.value;
  if (!accessToken) return adminJSON({ code: "INVALID_ADMIN_SESSION", message: "管理会话已失效" }, 401);
  try {
    const { response, payload } = await forwardAdmin("/api/v1/admin/billing/ingest-status", "GET", request, { accessToken });
    return adminJSON(payload, response.status);
  } catch {
    return upstreamUnavailable();
  }
}
