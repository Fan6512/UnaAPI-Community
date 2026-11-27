import { NextRequest } from "next/server";
import {
  adminJSON,
  forwardAdmin,
  upstreamUnavailable,
} from "@/lib/admin-proxy";
export async function GET(
  request: NextRequest,
  context: { params: Promise<{ request: string }> },
) {
  const accessToken = request.cookies.get("una_admin_access")?.value;
  if (!accessToken)
    return adminJSON(
      { code: "INVALID_ADMIN_SESSION", message: "管理会话已失效" },
      401,
    );
  const id = (await context.params).request.trim();
  if (!/^[A-Za-z0-9_-]{1,64}$/.test(id))
    return adminJSON(
      { code: "VALIDATION_ERROR", message: "请求编号无效" },
      400,
    );
  try {
    const { response, payload } = await forwardAdmin(
      `/api/v1/admin/requests/detail?id=${encodeURIComponent(id)}`,
      "GET",
      request,
      { accessToken },
    );
    return adminJSON(payload, response.status);
  } catch {
    return upstreamUnavailable();
  }
}
