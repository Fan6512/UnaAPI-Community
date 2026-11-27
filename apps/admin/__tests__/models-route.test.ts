// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { NextRequest } from "next/server";
import { POST } from "@/app/api/models/route";

const validBody = {
  model: "una-text", display_name: "Una Text", provider: "una", type: "text", pricing_unit: "per_token",
  input_price: "1.000000", output_price: "2.000000", unit_price: null, cache_hit_ratio: "1.0000",
  cost_input_price: "0.400000", cost_output_price: "0.800000", cost_unit_price: null, cost_cache_hit_ratio: "1.0000",
  status: "active",
  channel_id: "a".repeat(32), upstream_model: "upstream-text", newapi_channel_id: 7,
  priority: 0, weight: 1, cost_ratio: "1.0000", verification_evidence: { price_source: { kind: "manual_account", reference: "synthetic contract", currency: "CNY", unit: "per_million_tokens", channel_id: "a".repeat(32), observed_at: "2026-10-24T03:00:00Z", input: "0.400000", output: "0.800000" }, compatibility_confirmed: true, upstream_call_verified: false },
  supports_vision: false, supports_function_calling: true, supports_json_mode: true,
  supports_thinking: false, supports_streaming: true, max_context: 8192, api_format: "openai",
};

function request(body: unknown) {
  return new NextRequest("http://admin.local/admin/api/models", {
    method: "POST",
    headers: { origin: "http://admin.local", "content-type": "application/json", cookie: "una_admin_access=admin-token" },
    body: JSON.stringify(body),
  });
}

describe("admin model pricing BFF", () => {
  beforeEach(() => { process.env.ADMIN_ORIGIN = "http://admin.local"; vi.stubGlobal("fetch", vi.fn()); });
  afterEach(() => { vi.unstubAllGlobals(); delete process.env.ADMIN_ORIGIN; });

  it("forwards a Decimal-string mutation only to the explicit Business API path", async () => {
    vi.mocked(fetch).mockResolvedValue(new Response(JSON.stringify({ data: { model: "una-text", revision: 1 } }), { status: 201, headers: { "content-type": "application/json" } }));
    const response = await POST(request(validBody));
    expect(response.status).toBe(201);
    expect(fetch).toHaveBeenCalledTimes(1);
    const [url, init] = vi.mocked(fetch).mock.calls[0];
    expect(url).toBe("http://127.0.0.1:8081/api/v1/admin/models");
    expect(init?.method).toBe("POST");
    expect((init?.headers as Record<string, string>).authorization).toBe("Bearer admin-token");
    expect((init?.headers as Record<string, string>)["x-idempotency-key"]).toMatch(/^[0-9a-f-]{36}$/);
    expect(JSON.parse(String(init?.body))).toEqual({ ...validBody, sales_policy: null, reason: "Admin上架文本模型: una-text", require_consistent_routing: true });
  });

  it("rejects numeric prices before the upstream request", async () => {
    const response = await POST(request({ ...validBody, input_price: 1.25 }));
    expect(response.status).toBe(400);
    expect(fetch).not.toHaveBeenCalled();
  });
  it("rejects legacy unit encodings on the sole pricing contract", async () => {
    const response = await POST(request({ ...validBody, type: "token", pricing_unit: "per_1k_tokens", status: "enabled" }));
    expect(response.status).toBe(400);
    expect(fetch).not.toHaveBeenCalled();
  });

  it("rejects a legacy create body without publication mapping and capabilities", async () => {
    const { channel_id: _channelID, upstream_model: _upstream, max_context: _maxContext, api_format: _apiFormat, ...legacyBody } = validBody;
    const response = await POST(request(legacyBody));
    expect(response.status).toBe(400);
    expect(fetch).not.toHaveBeenCalled();
  });
});
