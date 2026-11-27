export const MODEL_TYPES = ["text", "image", "video", "embedding", "audio", "rerank", "moderation"] as const;
export const PRICING_UNITS = ["per_token", "per_image", "per_second", "per_request"] as const;
export const MODEL_CAPABILITIES = ["vision", "function_calling", "json_mode", "thinking", "streaming"] as const;
export const API_FORMATS = ["openai", "custom"] as const;

export type ModelType = (typeof MODEL_TYPES)[number];
export type PricingUnit = (typeof PRICING_UNITS)[number];
export type ModelCapability = (typeof MODEL_CAPABILITIES)[number];
export type APIFormat = (typeof API_FORMATS)[number];

export type CatalogModel = {
  model: string;
  display_name: string;
  type: ModelType;
  pricing_unit: PricingUnit;
  capabilities: ModelCapability[];
  max_context: number;
  api_format: APIFormat;
  playground_supported: boolean;
};

const catalogFields = [
  "model",
  "display_name",
  "type",
  "pricing_unit",
  "capabilities",
  "max_context",
  "api_format",
  "playground_supported",
] as const;

// 公共目录采用精确字段白名单；任何额外内部字段都会使整条响应失效。
export function readCatalogModel(value: unknown): CatalogModel | null {
  if (!isRecord(value) || !hasExactKeys(value, catalogFields)) return null;
  if (!isBoundedText(value.model, 100) || !isBoundedText(value.display_name, 100)) return null;
  if (!isOneOf(value.type, MODEL_TYPES) || !isOneOf(value.pricing_unit, PRICING_UNITS)) return null;
  if (!Array.isArray(value.capabilities) || value.capabilities.length > MODEL_CAPABILITIES.length) return null;

  const capabilities: ModelCapability[] = [];
  for (const capability of value.capabilities) {
    if (!isOneOf(capability, MODEL_CAPABILITIES) || capabilities.includes(capability)) return null;
    capabilities.push(capability);
  }

  if (typeof value.max_context !== "number" || !Number.isSafeInteger(value.max_context) || value.max_context < 1 || value.max_context > 0xffffffff) return null;
  if (!isOneOf(value.api_format, API_FORMATS) || typeof value.playground_supported !== "boolean") return null;

  return {
    model: value.model,
    display_name: value.display_name,
    type: value.type,
    pricing_unit: value.pricing_unit,
    capabilities,
    max_context: value.max_context,
    api_format: value.api_format,
    playground_supported: value.playground_supported,
  };
}

export function readCatalogListPayload(payload: unknown): CatalogModel[] | null {
  if (!isRecord(payload) || !hasExactKeys(payload, ["data"]) || !Array.isArray(payload.data)) return null;
  const models: CatalogModel[] = [];
  const aliases = new Set<string>();
  for (const item of payload.data) {
    const model = readCatalogModel(item);
    if (!model || aliases.has(model.model)) return null;
    aliases.add(model.model);
    models.push(model);
  }
  return models;
}

export function readCatalogDetailPayload(payload: unknown): CatalogModel | null {
  if (!isRecord(payload) || !hasExactKeys(payload, ["data"])) return null;
  return readCatalogModel(payload.data);
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return Boolean(value) && typeof value === "object" && !Array.isArray(value);
}

function hasExactKeys(value: Record<string, unknown>, allowed: readonly string[]): boolean {
  const keys = Object.keys(value);
  return keys.length === allowed.length && keys.every((key) => allowed.includes(key));
}

function isBoundedText(value: unknown, maxLength: number): value is string {
  return typeof value === "string" && value.length > 0 && value.length <= maxLength && !/[\u0000-\u001f\u007f]/.test(value);
}

function isOneOf<const T extends readonly string[]>(value: unknown, values: T): value is T[number] {
  return typeof value === "string" && values.includes(value);
}