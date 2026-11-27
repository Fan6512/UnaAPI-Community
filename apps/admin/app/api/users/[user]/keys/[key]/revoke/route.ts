import { NextRequest } from "next/server";
import {
  adminJSON,
  forwardAdmin,
  upstreamUnavailable,
} from "@/lib/admin-proxy";
import { adminUserID } from "@/lib/user-schemas";
export async function POST(
  request: NextRequest,
  ctx: { params: Promise<{ user: string; key: string }> },
) {
  const token = request.cookies.get("una_admin_access")?.value;
  if (!token)
    return adminJSON(
      { code: "INVALID_ADMIN_SESSION", message: "管理会话已失效" },
      401,
    );
  const p = await ctx.params;
  const user = adminUserID.safeParse(p.user),
    key = adminUserID.safeParse(p.key);
  if (!user.success || !key.success)
    return adminJSON(
      { code: "VALIDATION_ERROR", message: "用户或 Key 编号无效" },
      400,
    );
  try {
    const { response, payload } = await forwardAdmin(
      "/api/v1/admin/users/keys/revoke",
      "POST",
      request,
      { accessToken: token, body: { user_id: user.data, key_id: key.data } },
    );
    return adminJSON(payload, response.status);
  } catch {
    return upstreamUnavailable();
  }
}
