export type AdminPricingStatus = "active" | "deprecated";
export type AdminPricingUnit = "per_token" | "per_image" | "per_second" | "per_request";
export type AdminPricingType = "text" | "image" | "video" | "embedding" | "audio" | "rerank" | "moderation";
export type SalesPolicy = { timezone: string; start: string; end: string; multiplier: string };

export type AdminPricing = {
	 sales_policy?: SalesPolicy | null;
	 configuration_state?: string;
	 effective_revision?: number;
  id: string;
  model: string;
  display_name: string;
  provider: string;
  type: AdminPricingType;
  pricing_unit: AdminPricingUnit;
  input_price: string | null;
  output_price: string | null;
  unit_price: string | null;
  cache_hit_ratio: string;
  cost_input_price: string | null;
  cost_output_price: string | null;
  cost_unit_price: string | null;
  cost_cache_hit_ratio: string | null;
  input_margin: string | null;
  output_margin: string | null;
  unit_margin: string | null;
  v1_status: "candidate" | "enabled" | "unsupported" | "blocked_by_poc";
  status: AdminPricingStatus;
  serving: boolean;
  revision: number;
  created_at: string;
  updated_at: string;
};

export type AdminPricingPage = {
  items: AdminPricing[];
  page: number;
  page_size: number;
  total: number;
};

export type AdminPricingRevision = {
  id: string;
  model: string;
  revision: number;
  snapshot: AdminPricing;
  changed_by?: string;
  reason: string;
  idempotency_key?: string;
  created_at: string;
};
