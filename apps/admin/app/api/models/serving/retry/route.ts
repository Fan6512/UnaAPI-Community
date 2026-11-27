import { NextRequest } from "next/server";
import { adminJSON, forwardAdmin, parseAdminJSON, requestIdempotencyKey, upstreamUnavailable } from "@/lib/admin-proxy";
import { modelServingRetrySchema } from "@/lib/schemas";

export async function POST(request: NextRequest) {
  const accessToken = request.cookies.get("una_admin_access")?.value;
  if (!accessToken) return adminJSON({ code: "INVALID_ADMIN_SESSION", message: "管理会话已失效" }, 401);
  const parsed = await parseAdminJSON(request, modelServingRetrySchema);
  if ("response" in parsed) return parsed.response;
  try {
    const { response, payload } = await forwardAdmin("/api/v1/admin/models/serving/retry", "POST", request, {
      body: parsed.data,
      accessToken,
      idempotencyKey: requestIdempotencyKey(request),
    });
    return adminJSON(payload, response.status);
  } catch {
    return upstreamUnavailable();
  }
}
