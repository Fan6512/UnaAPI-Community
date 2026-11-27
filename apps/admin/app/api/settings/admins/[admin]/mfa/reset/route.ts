import { NextRequest } from "next/server";
import {
  adminJSON,
  forwardAdmin,
  parseAdminJSON,
  upstreamUnavailable,
} from "@/lib/admin-proxy";
import { hexID, mfaResetSchema } from "@/lib/governance-schemas";
export async function POST(
  request: NextRequest,
  ctx: { params: Promise<{ admin: string }> },
) {
  const token = request.cookies.get("una_admin_access")?.value;
  if (!token)
    return adminJSON(
      { code: "INVALID_ADMIN_SESSION", message: "管理会话已失效" },
      401,
    );
  const id = hexID.safeParse((await ctx.params).admin);
  if (!id.success)
    return adminJSON(
      { code: "VALIDATION_ERROR", message: "管理员编号无效" },
      400,
    );
  const parsed = await parseAdminJSON(request, mfaResetSchema);
  if ("response" in parsed) return parsed.response;
  try {
    const { response, payload } = await forwardAdmin(
      "/api/v1/admin/settings/mfa/reset",
      "POST",
      request,
      { accessToken: token, body: { id: id.data, ...parsed.data } },
    );
    return adminJSON(payload, response.status);
  } catch {
    return upstreamUnavailable();
  }
}
