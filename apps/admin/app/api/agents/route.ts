import { NextRequest } from "next/server";
import { adminJSON, forwardAdmin, upstreamUnavailable } from "@/lib/admin-proxy";

export async function GET(request: NextRequest) {
  const token = request.cookies.get("una_admin_access")?.value;
  if (!token)
    return adminJSON({ code: "INVALID_ADMIN_SESSION", message: "管理会话已失效" }, 401);
  const q = new URLSearchParams({ role: "agent" });
  for (const k of ["limit", "offset", "agent_status"]) {
    const v = request.nextUrl.searchParams.get(k)?.trim();
    if (v) q.set(k, v.slice(0, 254));
  }
  try {
    const { response, payload } = await forwardAdmin(
      `/api/v1/admin/agents?${q}`,
      "GET",
      request,
      { accessToken: token },
    );
    return adminJSON(payload, response.status);
  } catch {
    return upstreamUnavailable();
  }
}
