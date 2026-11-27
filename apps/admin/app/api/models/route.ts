import { NextRequest } from "next/server";
import { z } from "zod";
import { adminJSON, forwardAdmin, parseAdminJSON, requestIdempotencyKey, upstreamUnavailable } from "@/lib/admin-proxy";
import { createModelPricingSchema } from "@/lib/schemas";
import { onboardingEvidenceSchema, imageOnboardingEvidenceSchema } from "@/lib/onboarding-evidence";
import { exactCostRatio } from "@/lib/onboarding-cost";

const textOnboardingSchema = z.object({
  ...createModelPricingSchema.shape,
  type: z.literal("text"),
  pricing_unit: z.literal("per_token"),
  api_format: z.literal("openai"),
  verification_evidence: onboardingEvidenceSchema,
}).omit({ reason: true }).strict()
  .transform((data): z.input<typeof createModelPricingSchema> => ({ ...data, reason: `Admin上架文本模型: ${data.model}` }))
  .pipe(createModelPricingSchema);
const imageOnboardingSchema=z.object({...createModelPricingSchema.shape,type:z.literal('image'),pricing_unit:z.literal('per_image'),api_format:z.literal('openai'),verification_evidence:imageOnboardingEvidenceSchema}).omit({reason:true}).strict().transform((data):z.input<typeof createModelPricingSchema>=>({...data,reason:`Admin上架图片模型: ${data.model}`})).pipe(createModelPricingSchema);
const onboardingSchema=z.union([textOnboardingSchema,imageOnboardingSchema]);

export async function GET(request: NextRequest) {
  const accessToken = request.cookies.get("una_admin_access")?.value;
  if (!accessToken) return adminJSON({ code: "INVALID_ADMIN_SESSION", message: "管理会话已失效" }, 401);
  const page = boundedInteger(request.nextUrl.searchParams.get("page"), 1, 1, 100000);
  const pageSize = boundedInteger(request.nextUrl.searchParams.get("page_size"), 20, 1, 100);
  if (!page || !pageSize) return adminJSON({ code: "VALIDATION_ERROR", message: "分页参数无效" }, 400);
  const query = new URLSearchParams({ page: String(page), page_size: String(pageSize) });
  const search = request.nextUrl.searchParams.get("search")?.trim();
  const status = request.nextUrl.searchParams.get("status")?.trim();
  if (search) query.set("search", search.slice(0, 100));
  if (status === "active" || status === "deprecated") query.set("status", status);
  try {
    const { response, payload } = await forwardAdmin(`/api/v1/admin/models?${query}`, "GET", request, { accessToken });
    return adminJSON(payload, response.status);
  } catch {
    return upstreamUnavailable();
  }
}


export async function POST(request: NextRequest) {
  const accessToken = request.cookies.get("una_admin_access")?.value;
  if (!accessToken) return adminJSON({ code: "INVALID_ADMIN_SESSION", message: "管理会话已失效" }, 401);
  const parsed = await parseAdminJSON(request, onboardingSchema);
  if ("response" in parsed) return parsed.response;
  if(parsed.data.type==='image'){
    const evidence=imageOnboardingEvidenceSchema.parse(parsed.data.verification_evidence);
    if(evidence.image_contract.channel_id!==parsed.data.channel_id||evidence.image_contract.supplier!==parsed.data.provider||evidence.image_contract.upstream_model!==parsed.data.upstream_model||Number(parsed.data.cost_ratio)!==1||parsed.data.unit_price===null||parsed.data.cost_unit_price===null)return adminJSON({code:'VALIDATION_ERROR',message:'图片价格或合同身份不一致'},400);
    try{const {response,payload}=await forwardAdmin('/api/v1/admin/models','POST',request,{body:{...parsed.data,require_consistent_routing:true},accessToken,idempotencyKey:requestIdempotencyKey(request)});return adminJSON(payload,response.status)}catch{return upstreamUnavailable()}
  }
  const evidence = onboardingEvidenceSchema.parse(parsed.data.verification_evidence);
  try {
    if (evidence.price_source.channel_id !== parsed.data.channel_id ||
      Number(parsed.data.cost_ratio) !== 1 || Number(parsed.data.cache_hit_ratio) !== 1 ||
      parsed.data.cost_cache_hit_ratio === null || Number(parsed.data.cost_cache_hit_ratio) !== 1 ||
      exactCostRatio(parsed.data.cost_input_price, parsed.data.cost_output_price, evidence.price_source.input, evidence.price_source.output) !== "1.0000") {
      return adminJSON({ code: "VALIDATION_ERROR", message: "请确认渠道实际成本与无缓存折扣口径" }, 400);
    }
  } catch {
    return adminJSON({ code: "VALIDATION_ERROR", message: "请确认渠道实际成本与无缓存折扣口径" }, 400);
  }
  try {
    // 动态路由校验属于Business事务；预检会阻断响应丢失后的成功receipt重放。
    const { response, payload } = await forwardAdmin("/api/v1/admin/models", "POST", request, {
      body: { ...parsed.data, require_consistent_routing: true },
      accessToken,
      idempotencyKey: requestIdempotencyKey(request),
    });
    return adminJSON(payload, response.status);
  } catch {
    return upstreamUnavailable();
  }
}

function boundedInteger(raw: string | null, fallback: number, min: number, max: number) {
  if (!raw) return fallback;
  const value = Number(raw);
  return Number.isInteger(value) && value >= min && value <= max ? value : null;
}
