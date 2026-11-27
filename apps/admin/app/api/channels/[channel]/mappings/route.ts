import { NextRequest } from "next/server";
import { adminJSON, forwardAdmin, parseAdminJSON, requestIdempotencyKey, upstreamUnavailable } from "@/lib/admin-proxy";
import { createChannelMappingSchema } from "@/lib/schemas";
import { validAdminID } from "../../_shared";
import { onboardingAnyEvidenceSchema } from "@/lib/onboarding-evidence";

const onboardingSchema = createChannelMappingSchema.omit({ reason: true }).strict()
  .transform((data) => ({ ...data, reason: `Admin上架文本模型: ${data.model}` }))
  .pipe(createChannelMappingSchema);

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
      `/api/v1/admin/channels/mappings?channel_id=${id}`,
      "GET",
      request,
      { accessToken },
    );
    return adminJSON(payload, response.status);
  } catch {
    return upstreamUnavailable();
  }
}

export async function POST(request: NextRequest, context: Context) {
  const accessToken = request.cookies.get("una_admin_access")?.value;
  if (!accessToken) return adminJSON({ code: "INVALID_ADMIN_SESSION", message: "管理会话已失效" }, 401);
  const id = validAdminID((await context.params).channel);
  if (!id) return adminJSON({ code: "VALIDATION_ERROR", message: "渠道标识无效" }, 400);
  const parsed = await parseAdminJSON(request, onboardingSchema);
  if ("response" in parsed) return parsed.response;
  if (parsed.data.channel_id !== id) return adminJSON({ code: "VALIDATION_ERROR", message: "渠道标识不一致" }, 400);
  const evidence = onboardingAnyEvidenceSchema.safeParse(parsed.data.verification_evidence);
  if (!evidence.success || ('price_source' in evidence.data?evidence.data.price_source.channel_id:evidence.data.image_contract.channel_id) !== id || !evidence.data.pricing_revision) {
    return adminJSON({ code: "VALIDATION_ERROR", message: "请确认渠道实际成本、来源与模型价格版本" }, 400);
  }
  const contract = "image_contract" in evidence.data && evidence.data.image_capabilities ? evidence.data.image_contract : undefined;
  if (contract && (contract.upstream_model !== parsed.data.upstream_model ||
      (contract.state === "planned" && parsed.data.status !== "disabled"))) {
    return adminJSON({ code: "VALIDATION_ERROR", message: "图片模型合同身份或候选状态不一致" }, 400);
  }
  try {
    // 先由 Business 重放已提交 receipt；首次写入的成本/状态校验在价格锁内执行。
    const { response, payload } = await forwardAdmin("/api/v1/admin/channels/mappings", "POST", request, {
      body: { ...parsed.data, ...(contract ? { reason: `Admin上架图片模型: ${parsed.data.model}` } : {}), expected_pricing_revision: evidence.data.pricing_revision, require_consistent_routing: true, require_onboarding_evidence: true },
      accessToken,
      idempotencyKey: requestIdempotencyKey(request),
    });
    return adminJSON(payload, response.status);
  } catch {
    return upstreamUnavailable();
  }
}
