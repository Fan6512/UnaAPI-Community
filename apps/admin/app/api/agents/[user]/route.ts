import { NextRequest } from "next/server";
import {
  adminJSON,
  parseAdminJSON,
} from "@/lib/admin-proxy";
import { agentUserID, agentStatusMutationSchema } from "@/lib/referral-schemas";

export async function PATCH(
  request: NextRequest,
  ctx: { params: Promise<{ user: string }> },
) {
  const token = request.cookies.get("una_admin_access")?.value;
  if (!token)
    return adminJSON({ code: "INVALID_ADMIN_SESSION", message: "管理会话已失效" }, 401);
  const uid = agentUserID.safeParse((await ctx.params).user);
  if (!uid.success)
    return adminJSON({ code: "VALIDATION_ERROR", message: "用户 ID 无效" }, 400);
  const parsed = await parseAdminJSON(request, agentStatusMutationSchema);
  if ("response" in parsed) return parsed.response;
  return adminJSON({ code: "AGENT_WRITE_UNAVAILABLE", message: "代理管理写操作尚未开放" }, 410);
}
