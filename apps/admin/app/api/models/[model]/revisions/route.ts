import { NextRequest } from "next/server";
import { adminJSON, forwardAdmin, upstreamUnavailable } from "@/lib/admin-proxy";

type RouteContext = { params: Promise<{ model: string }> };

export async function GET(request: NextRequest, context: RouteContext) {
  const accessToken = request.cookies.get("una_admin_access")?.value;
  if (!accessToken) return adminJSON({ code: "INVALID_ADMIN_SESSION", message: "管理会话已失效" }, 401);
  const model = (await context.params).model.trim();
  if (!model || model.length > 100 || /[\u0000-\u001f\u007f]/.test(model)) return adminJSON({ code: "VALIDATION_ERROR", message: "模型标识无效" }, 400);
  const rawLimit = Number(request.nextUrl.searchParams.get("limit") || "20");
  if (!Number.isInteger(rawLimit) || rawLimit < 1 || rawLimit > 100) return adminJSON({ code: "VALIDATION_ERROR", message: "历史数量无效" }, 400);
  try {
    const path = `/api/v1/admin/models/revisions?model=${encodeURIComponent(model)}&limit=${rawLimit}`;
    const { response, payload } = await forwardAdmin(path, "GET", request, { accessToken });
    return adminJSON(payload, response.status);
  } catch {
    return upstreamUnavailable();
  }
}
