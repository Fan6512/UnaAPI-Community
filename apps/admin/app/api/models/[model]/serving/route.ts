import { NextRequest } from "next/server";
import { adminJSON, forwardAdmin, parseAdminJSON, requestIdempotencyKey, upstreamUnavailable } from "@/lib/admin-proxy";
import { modelServingSchema } from "@/lib/schemas";

type Context = { params: Promise<{ model: string }> };

export async function PATCH(request: NextRequest, context: Context) {
  const accessToken = request.cookies.get("una_admin_access")?.value;
  if (!accessToken) return adminJSON({ code: "INVALID_ADMIN_SESSION", message: "管理会话已失效" }, 401);
  const model = (await context.params).model.trim();
  if (!model || model.length > 100) return adminJSON({ code: "VALIDATION_ERROR", message: "模型标识无效" }, 400);
  const parsed = await parseAdminJSON(request, modelServingSchema);
  if ("response" in parsed) return parsed.response;
  try {
    const { response, payload } = await forwardAdmin(`/api/v1/admin/models/serving?model=${encodeURIComponent(model)}`, "PATCH", request, { body: parsed.data, accessToken, idempotencyKey: requestIdempotencyKey(request) });
    return adminJSON(payload, response.status);
  } catch {
    return upstreamUnavailable();
  }
}
