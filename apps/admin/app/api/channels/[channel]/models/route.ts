import { NextRequest } from "next/server";
import {
  adminJSON,
  forwardAdmin,
  upstreamUnavailable,
} from "@/lib/admin-proxy";
import { validAdminID } from "../../_shared";

type Context = { params: Promise<{ channel: string }> };
export async function GET(request: NextRequest, context: Context) {
  const accessToken = request.cookies.get("una_admin_access")?.value;
  if (!accessToken)
    return adminJSON(
      { code: "INVALID_ADMIN_SESSION", message: "管理会话已失效" },
      401,
    );
  const id = validAdminID((await context.params).channel);
  if (!id)
    return adminJSON(
      { code: "VALIDATION_ERROR", message: "渠道标识无效" },
      400,
    );
  try {
    const { response, payload } = await forwardAdmin(
      `/api/v1/admin/channels/models?id=${id}`,
      "GET",
      request,
      { accessToken },
    );
    return adminJSON(payload, response.status);
  } catch {
    return upstreamUnavailable();
  }
}
