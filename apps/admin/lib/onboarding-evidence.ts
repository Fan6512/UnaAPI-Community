import { z } from "zod";
import { imageCapabilitiesSchema } from "@/lib/image-capabilities";

const decimal = z.string().regex(/^\d{1,4}(?:\.\d{1,6})?$/);
export const onboardingEvidenceSchema = z.object({
  price_source: z.object({
    kind: z.literal("manual_account"),
    reference: z.string().trim().min(1).max(500),
    currency: z.literal("CNY"),
    unit: z.literal("per_million_tokens"),
    channel_id: z.string().regex(/^[a-f0-9]{32}$/),
    observed_at: z.iso.datetime({ offset: true }),
    input: decimal,
    output: decimal,
  }).strict(),
  compatibility_confirmed: z.literal(true),
  pricing_revision: z.number().int().positive().max(Number.MAX_SAFE_INTEGER).optional(),
  upstream_call_verified: z.literal(false),
}).strict();

export const imageContractSchema=z.object({version:z.literal(1),state:z.enum(['planned','confirmed']),scope:z.literal('real'),base_url:z.string().url().max(500),supplier:z.string().min(1).max(50),upstream_model:z.string().min(1).max(100),channel_id:z.string().regex(/^[a-f0-9]{32}$/),credential_fingerprint:z.string().regex(/^[a-f0-9]{64}$/),currency:z.literal('CNY'),unit:z.literal('per_image'),operation:z.literal('generation'),size:z.literal('NOT_APPLICABLE'),all_allowed_sizes_confirmed:z.boolean(),price_source:z.string().max(500),rules_source:z.string().max(500),contract_version:z.string().max(100),effective_from:z.iso.datetime({offset:true}),success_rule:z.literal('final_output'),zero_output_rule:z.enum(['hold','confirmed_zero']),failure_rule:z.literal('hold'),timeout_rule:z.literal('hold'),partial_rule:z.literal('hold'),input_image_rule:z.literal('NOT_APPLICABLE')}).strict();
export const imageOnboardingEvidenceSchema=z.object({image_contract:imageContractSchema,image_capabilities:imageCapabilitiesSchema.optional(),pricing_revision:z.number().int().positive().optional()}).strict().superRefine(({ image_contract: contract, image_capabilities: capabilities }, ctx) => {
  if (!capabilities) return;
  for (const field of ["price_source", "rules_source", "contract_version"] as const) {
    if (new TextEncoder().encode(contract[field]).length > 500 || /[\r\n]/.test(contract[field]) ||
        ((field === "price_source" || contract.state === "confirmed" || contract[field] !== "") && !contract[field].trim())) {
      ctx.addIssue({ code: "custom", path: ["image_contract", field], message: "请填写对应渠道的有效采购来源、收费规则和合同版本" });
    }
  }
  if (contract.state === "confirmed" && (!capabilities.confirmed || !contract.all_allowed_sizes_confirmed)) {
    ctx.addIssue({ code: "custom", path: ["image_contract", "state"], message: "确认固定价合同前须核对能力及所有允许尺寸和质量的采购同价" });
  }
});
export const onboardingAnyEvidenceSchema=z.union([onboardingEvidenceSchema,imageOnboardingEvidenceSchema]);

const textPricingEnvelopeSchema = z.object({
  data: z.object({
    model: z.string(),
    type: z.literal("text"),
    pricing_unit: z.literal("per_token"),
    status: z.literal("active"),
    v1_status: z.literal("enabled"),
    revision: z.number().int().positive().max(Number.MAX_SAFE_INTEGER),
    cost_input_price: decimal,
    cost_output_price: decimal,
    cost_cache_hit_ratio: z.string().regex(/^1(?:\.0{1,4})?$/),
  }),
});
export const onboardingPricingEnvelopeSchema=z.union([textPricingEnvelopeSchema,z.object({data:z.object({model:z.string(),type:z.literal('image'),pricing_unit:z.literal('per_image'),status:z.literal('active'),v1_status:z.enum(['candidate','enabled']),revision:z.number().int().positive(),unit_price:decimal,cost_unit_price:decimal})})]);
