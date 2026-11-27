import { NextRequest } from "next/server";
import {
  adminJSON,
  forwardAdmin,
  upstreamUnavailable,
} from "@/lib/admin-proxy";
import { adminUserID } from "@/lib/user-schemas";
export async function GET(
  request: NextRequest,
  ctx: { params: Promise<{ user: string }> },
) {
  const token = request.cookies.get("una_admin_access")?.value;
  if (!token)
    return adminJSON(
      { code: "INVALID_ADMIN_SESSION", message: "管理会话已失效" },
      401,
    );
  const id = adminUserID.safeParse((await ctx.params).user);
  if (!id.success)
    return adminJSON(
      { code: "VALIDATION_ERROR", message: "用户编号无效" },
      400,
    );
  const limit = request.nextUrl.searchParams.get("limit")?.trim() || "20";
  try {
    const { response, payload } = await forwardAdmin(
      `/api/v1/admin/users/security-events?id=${id.data}&limit=${encodeURIComponent(limit.slice(0, 3))}`,
      "GET",
      request,
      { accessToken: token },
    );
    return adminJSON(payload, response.status);
  } catch {
    return upstreamUnavailable();
  }
}
