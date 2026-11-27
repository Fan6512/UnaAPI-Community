import { NextRequest } from "next/server";
import {
  adminJSON,
  forwardAdmin,
  isSameOriginRequest,
  upstreamUnavailable,
} from "@/lib/admin-proxy";
import { validAdminID } from "../../_shared";

type Context = { params: Promise<{ channel: string }> };
export async function POST(request: NextRequest, context: Context) {
  const accessToken = request.cookies.get("una_admin_access")?.value;
  if (!accessToken)
    return adminJSON(
      { code: "INVALID_ADMIN_SESSION", message: "管理会话已失效" },
      401,
    );
  if (!isSameOriginRequest(request))
    return adminJSON(
      { code: "INVALID_ORIGIN", message: "请求来源校验失败" },
      403,
    );
  const id = validAdminID((await context.params).channel);
  if (!id)
    return adminJSON(
      { code: "VALIDATION_ERROR", message: "渠道标识无效" },
      400,
    );
  try {
    const { response, payload } = await forwardAdmin(
      `/api/v1/admin/channels/test?id=${id}`,
      "POST",
      request,
      { accessToken },
    );
    return adminJSON(payload, response.status);
  } catch {
    return upstreamUnavailable();
  }
}
