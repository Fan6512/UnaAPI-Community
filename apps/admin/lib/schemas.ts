import { z } from "zod";

export const emptySchema = z.object({}).strict();

export const loginSchema = z.object({
  email: z.string().email().max(254),
  password: z.string().min(1).max(256),
});

export const initialPasswordSchema = z.object({
  password: z.string().min(12).max(128).regex(/[A-Za-z]/).regex(/[0-9]/),
});

export const mfaCodeSchema = z.object({
  code: z.string().trim().min(6).max(64),
  recovery: z.boolean().optional().default(false),
});

export const stepUpSchema = z.object({
  code: z.string().trim().regex(/^\d{6}$/),
});


const decimalSchema = z.string().trim().regex(/^\d{1,4}(?:\.\d{1,6})?$/);
const ratioSchema = z.string().trim().regex(/^(?:0(?:\.\d{1,4})?|1(?:\.0{1,4})?)$/);
const nullableDecimalSchema = decimalSchema.nullable();
const nullableRatioSchema = ratioSchema.nullable();

const salesPolicySchema = z.object({
  timezone: z.string().trim().min(1).max(100).refine(value => { if(value === "Local") return false; try { new Intl.DateTimeFormat("en", {timeZone:value}); return true; } catch { return false; } }),
  start: z.string().regex(/^(?:[01]\d|2[0-3]):[0-5]\d$/),
  end: z.string().regex(/^(?:[01]\d|2[0-3]):[0-5]\d$/),
  multiplier: ratioSchema.refine(value => /[1-9]/.test(value)),
}).strict().refine(value => value.start !== value.end, {message:"闲时开始与结束不能相同"});

const modelPricingFields = {
  sales_policy: salesPolicySchema.nullable().optional().default(null),
  display_name: z.string().trim().min(1).max(100),
  provider: z.string().trim().min(1).max(50),
  type: z.enum(["text", "image", "video", "embedding", "audio", "rerank", "moderation"]),
  pricing_unit: z.enum(["per_token", "per_image", "per_second", "per_request"]),
  input_price: nullableDecimalSchema,
  output_price: nullableDecimalSchema,
  unit_price: nullableDecimalSchema,
  cache_hit_ratio: ratioSchema,
  cost_input_price: nullableDecimalSchema,
  cost_output_price: nullableDecimalSchema,
  cost_unit_price: nullableDecimalSchema,
  cost_cache_hit_ratio: nullableRatioSchema,
  status: z.enum(["active", "deprecated"]),
  reason: z.string().trim().min(3).max(500),
};

export const createModelPricingSchema = z.object({
  model: z.string().trim().min(1).max(100).refine((value) => !/[\u0000-\u001f\u007f]/.test(value)),
  ...modelPricingFields,
  // 创建即发布；映射与能力字段必须和价格在同一请求中提交。
  channel_id: z.string().regex(/^[a-f0-9]{32}$/),
  upstream_model: z.string().trim().min(1).max(150),
  newapi_channel_id: z.number().int().positive().optional().nullable(),
  priority: z.number().int().min(0).default(0),
  weight: z.number().int().min(1).default(1),
  cost_ratio: z.string().trim().regex(/^(?:[0-9]|[1-9][0-9])(?:\.\d{1,4})?$/).refine((value) => Number(value) > 0).default("1.0000"),
  verification_evidence: z.record(z.string().max(100), z.unknown()).optional(),
  supports_vision: z.boolean().default(false),
  supports_function_calling: z.boolean().default(false),
  supports_json_mode: z.boolean().default(false),
  supports_thinking: z.boolean().default(false),
  supports_streaming: z.boolean().default(false),
  max_context: z.number().int().positive(),
  api_format: z.enum(["openai", "custom"]),
  // 新建端点是“发布”而不是草稿保存；deprecated 会让刚发布模型立即不可见。
  status: z.literal("active"),
}).strict().superRefine((value, context) => {
  if (value.pricing_unit === "per_token") {
    for (const field of ["input_price", "output_price", "cost_input_price", "cost_output_price"] as const) {
      if (value[field] === null) context.addIssue({ code: "custom", path: [field], message: "按 Token 发布必须同时填写售价与成本" });
    }
    return;
  }
  for (const field of ["unit_price", "cost_unit_price"] as const) {
    if (value[field] === null) context.addIssue({ code: "custom", path: [field], message: "按单位发布必须同时填写售价与成本" });
  }
});

export const updateModelPricingSchema = z.object({
  ...modelPricingFields,
  expected_revision: z.number().int().positive().max(Number.MAX_SAFE_INTEGER),
}).strict();

const channelSettingsSchema = z.record(z.string().max(100), z.unknown());
const channelStatusSchema = z.enum(["active", "disabled"]);
const channelBaseUrlSchema = z.string().trim().url().max(500).refine((value) => value.startsWith("https://") || value.startsWith("http://"));
const channelReasonSchema = z.string().trim().min(2).max(500);
const channelFields = {
  name: z.string().trim().min(1).max(100),
  provider: z.string().trim().min(1).max(50).regex(/^[a-z0-9._-]+$/i),
  adapter_type: z.literal("openai-compatible"),
  base_url: channelBaseUrlSchema,
  region: z.string().trim().max(100),
  settings: channelSettingsSchema,
  default_priority: z.number().int().min(0).max(2_147_483_647),
  default_weight: z.number().int().min(1).max(2_147_483_647),
  status: channelStatusSchema,
};

export const createChannelSchema = z.object({
  ...channelFields,
  credential: z.string().trim().min(1).max(8192),
  reason: channelReasonSchema,
}).strict();

export const updateChannelSchema = z.object({
  ...channelFields,
  expected_version: z.number().int().positive().max(Number.MAX_SAFE_INTEGER),
  reason: channelReasonSchema,
}).strict();

export const rotateChannelCredentialSchema = z.object({
  credential: z.string().trim().min(1).max(8192),
  expected_version: z.number().int().positive().max(Number.MAX_SAFE_INTEGER),
  reason: channelReasonSchema,
}).strict();

export const adoptLegacyChannelSchema = z.object({
  mapping_id: z.string().regex(/^[a-f0-9]{32}$/),
  expected_version: z.number().int().positive().max(Number.MAX_SAFE_INTEGER),
  expected_mapping_version: z.number().int().positive().max(Number.MAX_SAFE_INTEGER),
  remote_channel_id: z.number().int().positive().max(Number.MAX_SAFE_INTEGER),
  reason: channelReasonSchema,
}).strict();

const channelMappingFields = {
  channel_id: z.string().regex(/^[a-f0-9]{32}$/),
  model: z.string().trim().min(1).max(100),
  upstream_model: z.string().trim().min(1).max(150),
  priority: z.number().int().min(0).max(2_147_483_647),
  weight: z.number().int().min(1).max(2_147_483_647),
  cost_ratio: z.string().trim().regex(/^(?:[0-9]|[1-9][0-9])(?:\.\d{1,4})?$/),
  status: channelStatusSchema,
  verification_evidence: channelSettingsSchema,
  reason: channelReasonSchema,
};

export const createChannelMappingSchema = z.object(channelMappingFields).strict();
export const updateChannelMappingSchema = z.object({
  ...channelMappingFields,
  expected_version: z.number().int().positive().max(Number.MAX_SAFE_INTEGER),
}).strict();

export const modelServingSchema = z.object({
  serving: z.boolean(),
  expected_revision: z.number().int().positive().max(Number.MAX_SAFE_INTEGER),
  reason: channelReasonSchema,
}).strict();

export const modelServingRetrySchema = z.object({
  model: z.string().trim().min(1).max(100),
  serving: z.boolean(),
  original_idempotency_key: z.string().trim().min(16).max(128),
  reason: channelReasonSchema,
}).strict();

const batchItemID = z.string().trim().min(1).max(64).regex(/^[a-zA-Z0-9._-]+$/);
const batchPreviewHash = z.string().regex(/^[a-f0-9]{64}$/).optional();
export const batchChannelsSchema = z.object({
  reason: channelReasonSchema,
  preview_hash: batchPreviewHash,
  items: z.array(z.object({
    item_id: batchItemID,
    channel: z.object(channelFields).strict(),
    credential: z.string().trim().min(1).max(8192).refine(value => !/[\r\n]/.test(value)),
  }).strict()).min(1).max(100),
}).strict();
