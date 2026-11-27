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
  for (const key of [
    "actor",
    "action",
    "resource_type",
    "resource_id",
    "outcome",
    "from",
    "to",
    "limit",
  ]) {
    const value = request.nextUrl.searchParams.get(key)?.trim();
    if (value) q.set(key, value.slice(0, 128));
  }
  try {
    const { response, payload } = await forwardAdmin(
      `/api/v1/admin/audit?${q}`,
      "GET",
      request,
      { accessToken: token },
    );
    return adminJSON(payload, response.status);
  } catch {
    return upstreamUnavailable();
  }
}
