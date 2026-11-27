import { z } from "zod";

// PR-B describes each channel/model's declared capabilities. These are not
// executable request permissions and cannot independently enable Serving.
const pixelSize = /^[1-9][0-9]{0,4}x[1-9][0-9]{0,4}$/;
const tierSize = /^(1K|2K|4K)$/;
const sizeValue = z.string().trim().max(20).refine(value => pixelSize.test(value) || tierSize.test(value) || value === "auto");

const customSizeSchema = z.object({
  min_width: z.number().int().min(64).max(16384),
  max_width: z.number().int().min(64).max(16384),
  min_height: z.number().int().min(64).max(16384),
  max_height: z.number().int().min(64).max(16384),
  step: z.number().int().min(1).max(4096),
}).strict().superRefine((value, ctx) => {
  if (value.min_width > value.max_width || value.min_height > value.max_height) {
    ctx.addIssue({ code: "custom", message: "自定义宽高范围上下限无效" });
  }
  if ((value.max_width - value.min_width) % value.step !== 0 ||
      (value.max_height - value.min_height) % value.step !== 0) {
    ctx.addIssue({ code: "custom", message: "自定义宽高范围与步长不一致" });
  }
});

const parameterValue = z.string().trim().min(1).max(40).regex(/^[a-zA-Z0-9_-]+$/);

/**
 * Model × channel mapping metadata, version 1.
 * max_n=1 and streaming=false are intentionally frozen until PR-C implements
 * the request, response, immutable price snapshot and settlement semantics.
 */
export const imageCapabilitiesSchema = z.object({
  version: z.literal(1),
  operation: z.literal("generation"),
  request_profile: z.enum(["openai_images", "ark_images", "siliconflow_images", "openai_chat_images"]),
  size_mode: z.enum(["provider_default", "choices", "tiers", "custom_range"]),
  default_size: sizeValue.nullable(),
  allowed_sizes: z.array(sizeValue).max(32),
  custom_size: customSizeSchema.nullable(),
  max_n: z.literal(1),
  streaming: z.literal(false),
  quality_values: z.array(parameterValue).max(16),
  style_values: z.array(parameterValue).max(16),
  output_formats: z.array(z.enum(["png", "jpeg", "webp"])).max(3),
  supports_watermark: z.boolean(),
  rules_source: z.string().trim().max(500),
  confirmed: z.boolean(),
}).strict().superRefine((value, ctx) => {
  const issue = (message: string) => ctx.addIssue({ code: "custom", message });
  if (value.confirmed && !value.rules_source) issue("已确认的能力必须提供供应商规则来源");
  for (const arr of [value.allowed_sizes, value.quality_values, value.style_values, value.output_formats]) {
    if (new Set(arr).size !== arr.length) issue("能力选项不得重复");
  }
  if (value.request_profile === "openai_chat_images" && (value.size_mode !== "provider_default" || value.default_size !== null || value.allowed_sizes.length || value.custom_size || value.quality_values.length || value.style_values.length || value.output_formats.length || value.supports_watermark)) {
    issue("Chat 生图首期仅支持供应商默认尺寸，不支持额外图片参数");
  }
  if (value.size_mode === "provider_default") {
    if (value.allowed_sizes.length || value.custom_size) issue("供应商默认尺寸不能同时声明可选尺寸或自定义范围");
    return;
  }
  if (value.size_mode === "custom_range") {
    if (!value.custom_size || value.allowed_sizes.length) issue("自定义尺寸必须提供范围与步长，不得混用枚举");
    if (value.default_size && !pixelSize.test(value.default_size)) issue("自定义模式的默认尺寸必须是像素宽高");
    if (value.default_size && value.custom_size && pixelSize.test(value.default_size)) {
      const [w, h] = value.default_size.split("x").map(Number);
      const c = value.custom_size;
      if (w < c.min_width || w > c.max_width || h < c.min_height || h > c.max_height ||
          (w - c.min_width) % c.step !== 0 || (h - c.min_height) % c.step !== 0) {
        issue("默认尺寸必须落在供应商自定义尺寸范围内");
      }
    }
    return;
  }
  if (value.custom_size || !value.default_size || !value.allowed_sizes.length ||
      !value.allowed_sizes.includes(value.default_size)) {
    issue("可选尺寸模式必须提供默认尺寸和包含该尺寸的选项列表");
  }
  const pattern = value.size_mode === "tiers" ? tierSize : pixelSize;
  if (value.allowed_sizes.some(size => !pattern.test(size))) issue("尺寸选项格式不符合当前尺寸模式");
});

export type ImageCapabilities = z.infer<typeof imageCapabilitiesSchema>;
