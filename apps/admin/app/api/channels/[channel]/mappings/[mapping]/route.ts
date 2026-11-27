import { NextRequest } from "next/server";
import {
  adminJSON,
  forwardAdmin,
  parseAdminJSON,
  requestIdempotencyKey,
  upstreamUnavailable,
} from "@/lib/admin-proxy";
import { updateChannelMappingSchema } from "@/lib/schemas";
import { validAdminID } from "../../../_shared";
import { z } from "zod";

type Context = { params: Promise<{ channel: string; mapping: string }> };

const imageConfirmation = z.object({
  model: z.string().trim().min(1).max(100),
  expected_version: z.number().int().positive(),
  expected_pricing_revision: z.number().int().positive(),
  expected_channel_version: z.number().int().positive(),
  expected_credential_version: z.number().int().positive(),
  procurement_price: z.string().regex(/^\d{1,4}(?:\.\d{1,6})?$/),
  price_source: z.string().trim().min(1).max(500),
  rules_source: z.string().trim().min(1).max(500),
  capability_source: z.string().trim().min(1).max(500),
  contract_version: z.string().trim().min(1).max(100),
  effective_from: z.iso.datetime({ offset: true }),
  all_allowed_sizes_confirmed: z.literal(true),
  reason: z.string().trim().min(2).max(500),
}).strict();

export async function POST(request: NextRequest, context: Context) {
  const accessToken = request.cookies.get("una_admin_access")?.value;
  if (!accessToken) return adminJSON({ code: "INVALID_ADMIN_SESSION", message: "管理会话已失效" }, 401);
  const params = await context.params;
  const channel = validAdminID(params.channel);
  const mapping = validAdminID(params.mapping);
  const key = request.headers.get("x-idempotency-key");
  if (!channel || !mapping || !key || !/^[A-Za-z0-9][A-Za-z0-9._:-]{15,95}$/.test(key)) {
    return adminJSON({ code: "VALIDATION_ERROR", message: "映射标识或幂等键无效" }, 400);
  }
  const parsed = await parseAdminJSON(request, imageConfirmation);
  if ("response" in parsed) return parsed.response;
  try {
    const { response, payload } = await forwardAdmin(
      `/api/v1/admin/channels/mappings/confirm-image?id=${mapping}`,
      "POST", request,
      { body: { ...parsed.data, channel_id: channel }, accessToken, idempotencyKey: key },
    );
    return adminJSON(payload, response.status);
  } catch {
    return upstreamUnavailable();
  }
}

export async function PATCH(request: NextRequest, context: Context) {
  const accessToken = request.cookies.get("una_admin_access")?.value;
  if (!accessToken)
    return adminJSON(
      { code: "INVALID_ADMIN_SESSION", message: "管理会话已失效" },
      401,
    );
  const params = await context.params;
  const channel = validAdminID(params.channel);
  const mapping = validAdminID(params.mapping);
  if (!channel || !mapping)
    return adminJSON(
      { code: "VALIDATION_ERROR", message: "映射标识无效" },
      400,
    );
  const parsed = await parseAdminJSON(request, updateChannelMappingSchema);
  if ("response" in parsed) return parsed.response;
  if (parsed.data.channel_id !== channel)
    return adminJSON(
      { code: "VALIDATION_ERROR", message: "渠道标识不一致" },
      400,
    );
  try {
    const { response, payload } = await forwardAdmin(
      `/api/v1/admin/channels/mappings/detail?id=${mapping}`,
      "PATCH",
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
