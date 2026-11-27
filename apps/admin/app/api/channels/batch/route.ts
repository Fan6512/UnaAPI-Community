import { NextRequest } from "next/server";
import { adminJSON, forwardAdmin, parseAdminJSON, upstreamUnavailable } from "@/lib/admin-proxy";
import { batchChannelsSchema } from "@/lib/schemas";

export async function POST(request: NextRequest) {
  const accessToken = request.cookies.get("una_admin_access")?.value;
  if (!accessToken) return adminJSON({ code: "INVALID_ADMIN_SESSION", message: "管理会话已失效" }, 401);
  const key = request.headers.get("x-idempotency-key") || "";
  if (!/^[A-Za-z0-9][A-Za-z0-9._:-]{15,95}$/.test(key)) return adminJSON({ code: "VALIDATION_ERROR", message: "批量操作必须使用固定幂等键" }, 400);
  const parsed = await parseAdminJSON(request, batchChannelsSchema, 2 * 1024 * 1024);
  if ("response" in parsed) return parsed.response;
  if (!parsed.data.preview_hash) return adminJSON({ code: "VALIDATION_ERROR", message: "请先预览当前批量操作" }, 400);
  try {
    const { response, payload } = await forwardAdmin("/api/v1/admin/channels/batch", "POST", request, { accessToken, body: parsed.data, idempotencyKey: key });
    return adminJSON(payload, response.status);
  } catch { return upstreamUnavailable(); }
}
