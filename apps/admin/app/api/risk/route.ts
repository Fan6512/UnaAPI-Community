import { NextRequest } from "next/server";
import {
  adminJSON,
  forwardAdmin,
  upstreamUnavailable,
} from "@/lib/admin-proxy";
export async function GET(request: NextRequest) {
  const token = request.cookies.get("una_admin_access")?.value;
  if (!token)
    return adminJSON(
      { code: "INVALID_ADMIN_SESSION", message: "管理会话已失效" },
      401,
    );
  const q = new URLSearchParams();
  for (const key of ["status", "risk_level", "assigned_to", "limit"]) {
    const value = request.nextUrl.searchParams.get(key)?.trim();
    if (value) q.set(key, value.slice(0, 100));
  }
  try {
    const { response, payload } = await forwardAdmin(
      `/api/v1/admin/risk/events?${q}`,
      "GET",
      request,
      { accessToken: token },
    );
    return adminJSON(payload, response.status);
  } catch {
    return upstreamUnavailable();
  }
}
