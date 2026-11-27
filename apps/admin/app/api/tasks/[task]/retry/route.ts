import { NextRequest } from "next/server";
import {
  adminJSON,
  forwardAdmin,
  parseAdminJSON,
  upstreamUnavailable,
} from "@/lib/admin-proxy";
import { hexID, taskRetrySchema } from "@/lib/governance-schemas";
export async function POST(
  request: NextRequest,
  ctx: { params: Promise<{ task: string }> },
) {
  const token = request.cookies.get("una_admin_access")?.value;
  if (!token)
    return adminJSON(
      { code: "INVALID_ADMIN_SESSION", message: "管理会话已失效" },
      401,
    );
  const id = hexID.safeParse((await ctx.params).task);
  if (!id.success)
    return adminJSON(
      { code: "VALIDATION_ERROR", message: "任务编号无效" },
      400,
    );
  const parsed = await parseAdminJSON(request, taskRetrySchema);
  if ("response" in parsed) return parsed.response;
  try {
    const { response, payload } = await forwardAdmin(
      "/api/v1/admin/tasks/retry",
      "POST",
      request,
      { accessToken: token, body: { id: id.data, ...parsed.data } },
    );
    return adminJSON(payload, response.status);
  } catch {
    return upstreamUnavailable();
  }
}
