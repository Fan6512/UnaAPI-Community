import { NextRequest } from "next/server";
import {
  adminJSON,
  parseAdminJSON,
} from "@/lib/admin-proxy";
import { withdrawalID, withdrawalActionSchema } from "@/lib/referral-schemas";

export async function PATCH(
  request: NextRequest,
  ctx: { params: Promise<{ id: string }> },
) {
  const token = request.cookies.get("una_admin_access")?.value;
  if (!token)
    return adminJSON({ code: "INVALID_ADMIN_SESSION", message: "管理会话已失效" }, 401);
  const wid = withdrawalID.safeParse((await ctx.params).id);
  if (!wid.success)
    return adminJSON({ code: "VALIDATION_ERROR", message: "提现记录 ID 无效" }, 400);
  const parsed = await parseAdminJSON(request, withdrawalActionSchema);
  if ("response" in parsed) return parsed.response;
  return adminJSON({ code: "COMMISSION_WITHDRAWAL_RETIRED", message: "旧佣金提现审核与打款操作已停用" }, 410);
}
