import { NextRequest } from "next/server";
import {
  adminJSON,
  forwardAdmin,
  parseAdminJSON,
  requestIdempotencyKey,
  upstreamUnavailable,
} from "@/lib/admin-proxy";
import { adminUserID, walletAdjustSchema } from "@/lib/user-schemas";
export async function POST(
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
  const parsed = await parseAdminJSON(request, walletAdjustSchema);
  if ("response" in parsed) return parsed.response;
  try {
    const { response, payload } = await forwardAdmin(
      "/api/v1/admin/users/wallet/adjust",
      "POST",
      request,
      {
        accessToken: token,
        idempotencyKey: requestIdempotencyKey(request),
        body: { id: id.data, ...parsed.data },
      },
    );
    return adminJSON(payload, response.status);
  } catch {
    return upstreamUnavailable();
  }
}
