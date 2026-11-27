import { describe, expect, it } from "vitest";
import { imageCapabilitiesSchema } from "@/lib/image-capabilities";
import { imageOnboardingEvidenceSchema } from "@/lib/onboarding-evidence";

const base = {
  version: 1,
  operation: "generation",
  request_profile: "openai_images",
  size_mode: "choices",
  default_size: "1024x1024",
  allowed_sizes: ["1024x1024", "1024x1536"],
  custom_size: null,
  max_n: 1,
  streaming: false,
  quality_values: [],
  style_values: [],
  output_formats: [],
  supports_watermark: false,
  rules_source: "供应商模型参数说明",
  confirmed: true,
} as const;

describe("PR-B image capabilities declaration", () => {
  it("accepts a model-specific pixel-size choice list with fixed single-output semantics", () => {
    expect(imageCapabilitiesSchema.parse(base)).toMatchObject({ max_n: 1, size_mode: "choices" });
  });

  it("supports provider-default without guessing a size or forwarding a size parameter", () => {
    expect(imageCapabilitiesSchema.safeParse({
      ...base, size_mode: "provider_default", default_size: null, allowed_sizes: [],
    }).success).toBe(true);
  });

  it("accepts only provider-default chat image declarations", () => {
    const chat = {
      ...base, request_profile: "openai_chat_images", size_mode: "provider_default",
      default_size: null, allowed_sizes: [], confirmed: false,
    };
    expect(imageCapabilitiesSchema.safeParse(chat).success).toBe(true);
    for (const value of [
      { ...chat, default_size: "1024x1024" },
      { ...chat, size_mode: "choices", default_size: "1024x1024", allowed_sizes: ["1024x1024"] },
      { ...chat, quality_values: ["high"] },
      { ...chat, style_values: ["natural"] },
      { ...chat, output_formats: ["png"] },
      { ...chat, supports_watermark: true },
    ]) {
      expect(imageCapabilitiesSchema.safeParse(value).success).toBe(false);
    }
  });

  it("supports 1K/2K/4K declared tiers without pretending they are exact pixels", () => {
    expect(imageCapabilitiesSchema.safeParse({
      ...base, request_profile: "ark_images", size_mode: "tiers",
      default_size: "2K", allowed_sizes: ["2K", "4K"],
    }).success).toBe(true);
  });

  it("requires bounded and stepped custom dimensions", () => {
    const custom = { ...base, size_mode: "custom_range", default_size: "1024x1024",
      allowed_sizes: [], custom_size: { min_width: 512, max_width: 1536, min_height: 512, max_height: 1536, step: 256 } };
    expect(imageCapabilitiesSchema.safeParse(custom).success).toBe(true);
    expect(imageCapabilitiesSchema.safeParse({ ...custom, custom_size: null }).success).toBe(false);
    expect(imageCapabilitiesSchema.safeParse({ ...custom, default_size: "1537x1536" }).success).toBe(false);
    expect(imageCapabilitiesSchema.safeParse({ ...custom, custom_size: { ...custom.custom_size, step: 200 } }).success).toBe(false);
  });

  it("rejects unsupported future execution options, cross-mode values, duplicates and unknown properties", () => {
    for (const value of [
      { ...base, max_n: 2 },
      { ...base, streaming: true },
      { ...base, size_mode: "tiers", allowed_sizes: ["1024x1024"] },
      { ...base, allowed_sizes: ["1024x1024", "1024x1024"] },
      { ...base, allowed_sizes: ["2K", "1024x1024"] },
      { ...base, default_size: "1536x1536" },
      { ...base, untrusted_extra_header: "X-Unrestricted" },
    ]) {
      expect(imageCapabilitiesSchema.safeParse(value).success).toBe(false);
    }
  });

  it("requires a source before the admin claims a capability is confirmed", () => {
    expect(imageCapabilitiesSchema.safeParse({ ...base, rules_source: "" }).success).toBe(false);
    expect(imageCapabilitiesSchema.safeParse({ ...base, confirmed: false, rules_source: "" }).success).toBe(true);
  });

  it("does not change the old fixed-price image evidence contract", () => {
    const image_contract = {
      version: 1, state: "planned", scope: "real",
      base_url: "https://example.com/v1", supplier: "example", upstream_model: "model-a",
      channel_id: "a".repeat(32), credential_fingerprint: "b".repeat(64),
      currency: "CNY", unit: "per_image", operation: "generation",
      size: "NOT_APPLICABLE", all_allowed_sizes_confirmed: false,
      price_source: "supplier price sheet", rules_source: "supplier rules", contract_version: "v1",
      effective_from: "2026-11-22T00:00:00.000Z", success_rule: "final_output",
      zero_output_rule: "hold", failure_rule: "hold", timeout_rule: "hold",
      partial_rule: "hold", input_image_rule: "NOT_APPLICABLE",
    };
    expect(imageOnboardingEvidenceSchema.safeParse({ image_contract }).success).toBe(true);
    expect(imageOnboardingEvidenceSchema.safeParse({ image_contract, image_capabilities: base }).success).toBe(true);
    for (const field of ["price_source", "rules_source", "contract_version"]) {
      expect(imageOnboardingEvidenceSchema.safeParse({ image_contract: { ...image_contract, [field]: " \u3000 " }, image_capabilities: base }).success).toBe(false);
    }
    expect(imageOnboardingEvidenceSchema.safeParse({ image_contract: { ...image_contract, rules_source: "", contract_version: "" }, image_capabilities: base }).success).toBe(true);
    expect(imageOnboardingEvidenceSchema.safeParse({ image_contract, image_capabilities: { ...base, max_n: 10 } }).success).toBe(false);
  });
});
