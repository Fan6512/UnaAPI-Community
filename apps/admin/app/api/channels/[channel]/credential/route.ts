import { NextRequest } from "next/server";
import {
  adminJSON,
  forwardAdmin,
  parseAdminJSON,
  requestIdempotencyKey,
  upstreamUnavailable,
} from "@/lib/admin-proxy";
import { rotateChannelCredentialSchema } from "@/lib/schemas";
import { validAdminID } from "../../_shared";

type Context = { params: Promise<{ channel: string }> };
export async function PUT(request: NextRequest, context: Context) {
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
  const parsed = await parseAdminJSON(request, rotateChannelCredentialSchema);
  if ("response" in parsed) return parsed.response;
  try {
    const { response, payload } = await forwardAdmin(
      `/api/v1/admin/channels/credential?id=${id}`,
      "PUT",
      request,
      {
        body: parsed.data,
        accessToken,
        idempotencyKey: requestIdempotencyKey(request),
      },
    );
    return adminJSON(payload, response.status);
  } catch {
    return upstreamUnavailable();
  }
}
