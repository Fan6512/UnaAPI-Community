import { NextRequest } from "next/server";
import { adminJSON, forwardAdmin, parseAdminJSON, requestIdempotencyKey, upstreamUnavailable } from "@/lib/admin-proxy";
import { updateModelPricingSchema } from "@/lib/schemas";

type RouteContext = { params: Promise<{ model: string }> };

export async function GET(request: NextRequest, context: RouteContext) {
  return forwardModelRequest(request, context, "GET");
}

export async function PATCH(request: NextRequest, context: RouteContext) {
  const accessToken = request.cookies.get("una_admin_access")?.value;
  if (!accessToken) return adminJSON({ code: "INVALID_ADMIN_SESSION", message: "管理会话已失效" }, 401);
  const model = await readModel(context);
  if (!model) return adminJSON({ code: "VALIDATION_ERROR", message: "模型标识无效" }, 400);
  const parsed = await parseAdminJSON(request, updateModelPricingSchema);
  if ("response" in parsed) return parsed.response;
  try {
    const path = `/api/v1/admin/models/detail?model=${encodeURIComponent(model)}`;
    const { response, payload } = await forwardAdmin(path, "PATCH", request, {
      body: parsed.data,
      accessToken,
      idempotencyKey: requestIdempotencyKey(request),
    });
    return adminJSON(payload, response.status);
  } catch {
    return upstreamUnavailable();
  }
}

async function forwardModelRequest(request: NextRequest, context: RouteContext, method: "GET") {
  const accessToken = request.cookies.get("una_admin_access")?.value;
  if (!accessToken) return adminJSON({ code: "INVALID_ADMIN_SESSION", message: "管理会话已失效" }, 401);
  const model = await readModel(context);
  if (!model) return adminJSON({ code: "VALIDATION_ERROR", message: "模型标识无效" }, 400);
  try {
    const { response, payload } = await forwardAdmin(`/api/v1/admin/models/detail?model=${encodeURIComponent(model)}`, method, request, { accessToken });
    return adminJSON(payload, response.status);
  } catch {
    return upstreamUnavailable();
  }
}

async function readModel(context: RouteContext) {
  const value = (await context.params).model.trim();
  return value.length > 0 && value.length <= 100 && !/[\u0000-\u001f\u007f]/.test(value) ? value : null;
}
