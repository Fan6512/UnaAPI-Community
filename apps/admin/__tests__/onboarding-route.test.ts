// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { NextRequest } from "next/server";
import { POST as createModel } from "@/app/api/models/route";
import { POST as createMapping } from "@/app/api/channels/[channel]/mappings/route";

const channelID = "a".repeat(32);
const context = { params: Promise.resolve({ channel: channelID }) };
const idempotencyKey = "onboarding-stable-key-123";
const evidence = {
  price_source: { kind: "manual_account", reference: "Account cost sheet", currency: "CNY", unit: "per_million_tokens", channel_id: channelID, observed_at: "2026-10-23T06:00:00Z", input: "0.400000", output: "0.800000" },
  compatibility_confirmed: true, pricing_revision: 1, upstream_call_verified: false,
};
const pricing = { model: "una-text", type: "text", pricing_unit: "per_token", status: "active", v1_status: "enabled", revision: 1, cost_input_price: "0.400000", cost_output_price: "0.800000", cost_cache_hit_ratio: "1.0000" };
const model = {
  model: "una-text", display_name: "Una Text", provider: "una", type: "text", pricing_unit: "per_token",
  input_price: "1.000000", output_price: "2.000000", unit_price: null, cache_hit_ratio: "1.0000",
  cost_input_price: "0.400000", cost_output_price: "0.800000", cost_unit_price: null, cost_cache_hit_ratio: "1.0000",
  status: "active", channel_id: channelID, upstream_model: "upstream-text",
  priority: 0, weight: 1, cost_ratio: "1.0000", verification_evidence: evidence,
  supports_vision: false, supports_function_calling: false, supports_json_mode: false,
  supports_thinking: false, supports_streaming: false, max_context: 32000, api_format: "openai",
};
const channel = {
  name: "Una Primary", provider: "una", adapter_type: "openai-compatible", base_url: "https://api.example.com",
  region: "cn", settings: {}, default_priority: 0, default_weight: 1, status: "active", credential: "test-credential",
};
const mapping = {
  channel_id: channelID, model: "una-text", upstream_model: "upstream-text", priority: 0, weight: 1,
  cost_ratio: "1.0000", status: "active",
  verification_evidence: evidence,
};

function request(body: unknown, authenticated = true, origin = "http://admin.local") {
  return new NextRequest("http://admin.local/admin/api/models", {
    method: "POST",
    headers: {
      origin, "content-type": "application/json", "x-idempotency-key": idempotencyKey,
      ...(authenticated ? { cookie: "una_admin_access=admin-token" } : {}),
    },
    body: JSON.stringify(body),
  });
}

const cases = [
  { name: "model", post: (req: NextRequest) => createModel(req), body: model, path: "/api/v1/admin/models", reason: "Admin上架文本模型: una-text" },
  { name: "mapping", post: (req: NextRequest) => createMapping(req, context), body: mapping, path: "/api/v1/admin/channels/mappings", reason: "Admin上架文本模型: una-text" },
];

describe("controlled onboarding BFF", () => {
  beforeEach(() => {
    process.env.ADMIN_ORIGIN = "http://admin.local";
    vi.stubGlobal("fetch", vi.fn().mockImplementation((url: string, init?: RequestInit) => Promise.resolve(new Response(JSON.stringify({ data: url.includes("/models/detail?") ? pricing : url.includes("/channels/mappings?") ? [] : { status: "configured_pending_sync" } }), { status: init?.method === "GET" ? 200 : 201, headers: { "content-type": "application/json" } }))));
  });
  afterEach(() => { vi.unstubAllGlobals(); delete process.env.ADMIN_ORIGIN; });

  it('forwards controlled image candidate and preserves typed contract without a second ratio',async()=>{
    const imageContract={version:1,state:'planned',scope:'real',base_url:'https://api.example.com',supplier:'una',upstream_model:'image-upstream',channel_id:channelID,credential_fingerprint:'f'.repeat(64),currency:'CNY',unit:'per_image',operation:'generation',size:'NOT_APPLICABLE',all_allowed_sizes_confirmed:false,price_source:'pending account sheet',rules_source:'',contract_version:'',effective_from:'2026-10-25T00:00:00Z',success_rule:'final_output',zero_output_rule:'hold',failure_rule:'hold',timeout_rule:'hold',partial_rule:'hold',input_image_rule:'NOT_APPLICABLE'};
    const image={...model,type:'image',pricing_unit:'per_image',input_price:null,output_price:null,unit_price:'0.3',cost_input_price:null,cost_output_price:null,cost_unit_price:'0.1',cost_cache_hit_ratio:null,upstream_model:'image-upstream',verification_evidence:{image_contract:imageContract}};
    const image_capabilities = {
      version: 1, operation: "generation", request_profile: "siliconflow_images", size_mode: "choices",
      default_size: "1024x1536", allowed_sizes: ["1024x1536"], custom_size: null, max_n: 1, streaming: false,
      quality_values: [], style_values: [], output_formats: ["png"], supports_watermark: false, rules_source: "", confirmed: false,
    };
    const verification_evidence = { ...image.verification_evidence, image_capabilities };
    const response=await createModel(request({...image, verification_evidence}));expect(response.status).toBe(201);
    const forwarded=JSON.parse(String(vi.mocked(fetch).mock.calls[0][1]?.body));expect(forwarded).toMatchObject({type:'image',pricing_unit:'per_image',unit_price:'0.3',cost_ratio:'1.0000',verification_evidence:{image_contract:{state:'planned',zero_output_rule:'hold'}}});expect(forwarded.verification_evidence.image_contract).not.toHaveProperty('cost_ratio');
    expect(forwarded.verification_evidence.image_capabilities).toEqual(image_capabilities);
    const imageMapping = { ...mapping, upstream_model: image.upstream_model, status: "disabled", verification_evidence: { ...verification_evidence, pricing_revision: 4 } };
    expect((await createMapping(request(imageMapping), context)).status).toBe(201);
    expect(JSON.parse(String(vi.mocked(fetch).mock.calls[1][1]?.body))).toMatchObject({ verification_evidence: imageMapping.verification_evidence, status: "disabled", expected_pricing_revision: 4 });
    vi.mocked(fetch).mockClear();
    expect((await createMapping(request({ ...imageMapping, upstream_model: "other" }), context)).status).toBe(400);
    expect((await createMapping(request({ ...imageMapping, status: "active" }), context)).status).toBe(400);
    expect((await createModel(request({ ...image, verification_evidence: { ...verification_evidence, image_contract: { ...imageContract, state: "confirmed", all_allowed_sizes_confirmed: true } } }))).status).toBe(400);
    expect(fetch).not.toHaveBeenCalled();
    vi.mocked(fetch).mockClear();expect((await createModel(request({...image,verification_evidence:{image_contract:{...imageContract,cost_ratio:'2'}}}))).status).toBe(400);expect(fetch).not.toHaveBeenCalled();
    expect((await createModel(request({...image,verification_evidence:{image_contract:{...imageContract,scope:'isolated_mock'}}}))).status).toBe(400);
  });

  describe.each(cases)("$name", ({ post, body, path, reason }) => {
    it("forwards strict DTO, server reason, session and stable retry idempotency to the allowlisted Business path", async () => {
      for (let attempt = 0; attempt < 2; attempt++) {
        const response = await post(request(body));
        expect(response.status).toBe(201);
        expect(await response.json()).toEqual({ data: { status: "configured_pending_sync" } });
      }
      const mutations = vi.mocked(fetch).mock.calls.filter(([, init]) => init?.method === "POST");
      expect(mutations).toHaveLength(2);
      for (const [url, init] of mutations) {
        expect(url).toBe(`http://127.0.0.1:8081${path}`);
        expect(init?.method).toBe("POST");
        expect(new Headers(init?.headers).get("authorization")).toBe("Bearer admin-token");
        expect(new Headers(init?.headers).get("x-idempotency-key")).toBe(idempotencyKey);
        expect(JSON.parse(String(init?.body))).toEqual({ ...body, reason, ...(path.endsWith("/models") ? { sales_policy: null } : {}), ...(path.endsWith("/mappings") ? { expected_pricing_revision: evidence.pricing_revision, require_onboarding_evidence: true } : {}), ...(path.endsWith("/models") || path.endsWith("/mappings") ? { require_consistent_routing: true } : {}) });
      }
    });
    it("rejects caller-supplied audit reason", async () => {
      expect((await post(request({ ...body, reason: "caller-forged-reason" }))).status).toBe(400);
      expect(fetch).not.toHaveBeenCalled();
    });
    it("rejects extra fields", async () => {
      expect((await post(request({ ...body, bypass_approval: true }))).status).toBe(400);
      expect(fetch).not.toHaveBeenCalled();
    });
    it("rejects a browser-supplied routing guard", async () => {
      expect((await post(request({ ...body, require_consistent_routing: false }))).status).toBe(400);
      expect(fetch).not.toHaveBeenCalled();
    });
    it("requires authentication", async () => {
      expect((await post(request(body, false))).status).toBe(401);
      expect(fetch).not.toHaveBeenCalled();
    });
    it("preserves same-origin enforcement", async () => {
      expect((await post(request(body, true, "https://foreign.example"))).status).toBe(403);
      expect(fetch).not.toHaveBeenCalled();
    });
    it("preserves Business step-up denial", async () => {
      vi.mocked(fetch).mockResolvedValue(new Response(JSON.stringify({ code: "STEP_UP_REQUIRED", message: "需要二次验证" }), { status: 403 }));
      const response = await post(request(body));
      expect(response.status).toBe(403);
      expect(await response.json()).toEqual({ code: "STEP_UP_REQUIRED", message: "需要二次验证" });
    });
    it("returns bounded upstream-unavailable failure", async () => {
      vi.mocked(fetch).mockRejectedValue(new Error("unavailable"));
      expect((await post(request(body))).status).toBe(503);
    });
  });

  it.each([
    { type: "image" }, { pricing_unit: "per_image" }, { api_format: "custom" },
    { input_price: 1.25 }, { cost_input_price: null }, { cost_output_price: null },
    { input_price: "-1" }, { output_price: "1e3" }, { max_context: 0 },
  ])("rejects unsupported model contract %j", async (invalid) => {
    expect((await createModel(request({ ...model, ...invalid }))).status).toBe(400);
    expect(fetch).not.toHaveBeenCalled();
  });

  it.each(["invalid", "b".repeat(32)])("rejects invalid or mismatched mapping channel %s", async (id) => {
    const response = await createMapping(request(mapping), { params: Promise.resolve({ channel: id }) });
    expect(response.status).toBe(400);
    expect(fetch).not.toHaveBeenCalled();
  });
  it.each([
    { ...evidence, price_source: { ...evidence.price_source, channel_id: "b".repeat(32) } },
    { ...evidence, price_source: { ...evidence.price_source, input: "0.500000" } },
    { ...evidence, price_source: { ...evidence.price_source, reference: "" } },
    { ...evidence, upstream_call_verified: true },
  ])("rejects unsupported or mismatched new-model cost evidence %j", async (verification_evidence) => {
    expect((await createModel(request({ ...model, verification_evidence }))).status).toBe(400);
    expect(fetch).not.toHaveBeenCalled();
  });
  it("requires mapping pricing revision and manual provenance", async () => {
    expect((await createMapping(request({ ...mapping, verification_evidence: {} }), context)).status).toBe(400);
    expect(fetch).not.toHaveBeenCalled();
  });
  it("rejects browser-supplied expected pricing revision", async () => {
    expect((await createMapping(request({ ...mapping, expected_pricing_revision: 1 }), context)).status).toBe(400);
    expect(fetch).not.toHaveBeenCalled();
  });
  it("lets Business replay committed mappings without a current model preflight", async () => {
    const original = { ...mapping, cost_ratio: "2.0000", verification_evidence: { ...evidence, price_source: { ...evidence.price_source, input: "0.800000", output: "1.600000" } } };
    const receipt = { data: { id: "original-mapping", replayed: true } };
    vi.mocked(fetch).mockImplementation(async (_url, init) => {
      expect(init?.method).toBe("POST");
      return new Response(JSON.stringify(receipt), { status: 200 });
    });
    for (let attempt = 0; attempt < 2; attempt++) {
      const response = await createMapping(request(original), context);
      expect(response.status).toBe(200); expect(await response.json()).toEqual(receipt);
    }
    const calls = vi.mocked(fetch).mock.calls;
    expect(calls).toHaveLength(2); expect(calls[0][1]?.body).toEqual(calls[1][1]?.body);
    for (const [url, init] of calls) {
      expect(url).toBe("http://127.0.0.1:8081/api/v1/admin/channels/mappings");
      expect(new Headers(init?.headers).get("x-idempotency-key")).toBe(idempotencyKey);
      expect(JSON.parse(String(init?.body))).toEqual({ ...original, reason: "Admin上架文本模型: una-text", expected_pricing_revision: 1, require_consistent_routing: true, require_onboarding_evidence: true });
    }
  });
  it.each([["PRICING_REVISION_CONFLICT", 409], ["VALIDATION_ERROR", 400], ["CHANNEL_ROUTING_CONFLICT", 409]] as const)("preserves transactional Business rejection %s", async (code, status) => {
    const conflict = { code, message: "Business 已拒绝本次写入" };
    vi.mocked(fetch).mockResolvedValue(new Response(JSON.stringify(conflict), { status }));
    const response = await createMapping(request(mapping), context);
    expect(response.status).toBe(status); expect(await response.json()).toEqual(conflict);
    expect(fetch).toHaveBeenCalledTimes(1);
    expect(JSON.parse(String(vi.mocked(fetch).mock.calls[0][1]?.body))).toMatchObject({ expected_pricing_revision: 1, require_onboarding_evidence: true });
  });
  it("rejects a browser-selected evidence guard", async () => {
    expect((await createMapping(request({ ...mapping, require_onboarding_evidence: false }), context)).status).toBe(400);
    expect(fetch).not.toHaveBeenCalled();
  });
  it("passes exact source costs unchanged to the locked Business validator", async () => {
    const verification_evidence = { ...evidence, price_source: { ...evidence.price_source, input: "0.800000", output: "1.600000" } };
    expect((await createMapping(request({ ...mapping, cost_ratio: "2.0000", verification_evidence }), context)).status).toBe(201);
    expect(fetch).toHaveBeenCalledTimes(1);
    expect(JSON.parse(String(vi.mocked(fetch).mock.calls[0][1]?.body))).toMatchObject({ cost_ratio: "2.0000", verification_evidence, require_onboarding_evidence: true });
  });
  it("forwards same-key model retries without dynamic routing prechecks", async () => {
    const receipt = { data: { model: "una-text", configuration_state: "configured_pending_sync" } };
    vi.mocked(fetch).mockImplementation(async (_url, init) => {
      expect(init?.method).toBe("POST");
      return new Response(JSON.stringify(receipt), { status: 201 });
    });
    for (let attempt = 0; attempt < 2; attempt++) {
      const response = await createModel(request(model));
      expect(response.status).toBe(201);
      expect(await response.json()).toEqual(receipt);
    }
    const calls = vi.mocked(fetch).mock.calls;
    expect(calls).toHaveLength(2);
    expect(calls[0][0]).toEqual(calls[1][0]);
    expect(calls[0][1]?.body).toEqual(calls[1][1]?.body);
    expect(new Headers(calls[0][1]?.headers).get("x-idempotency-key")).toBe(idempotencyKey);
    expect(new Headers(calls[1][1]?.headers).get("x-idempotency-key")).toBe(idempotencyKey);
    expect(JSON.parse(String(calls[0][1]?.body)).require_consistent_routing).toBe(true);
  });
  it("preserves candidate-saved routing conflicts from Business", async () => {
    const conflict = { code: "ONBOARDING_ROUTING_CONFLICT", message: "草稿已保存，发布未完成" };
    vi.mocked(fetch).mockResolvedValue(new Response(JSON.stringify(conflict), { status: 409 }));
    const response = await createModel(request(model));
    expect(response.status).toBe(409);
    expect(await response.json()).toEqual(conflict);
    expect(vi.mocked(fetch).mock.calls[0][1]?.method).toBe("POST");
  });
  it("preserves the atomic Mapping routing conflict", async () => {
    vi.mocked(fetch).mockResolvedValueOnce(new Response(JSON.stringify({ code: "CHANNEL_ROUTING_CONFLICT", message: "渠道路由参数不一致" }), { status: 409 }));
    const response = await createMapping(request(mapping), context);
    expect(response.status).toBe(409);
    expect(await response.json()).toEqual({ code: "CHANNEL_ROUTING_CONFLICT", message: "渠道路由参数不一致" });
    expect(JSON.parse(String(vi.mocked(fetch).mock.calls[0][1]?.body)).require_consistent_routing).toBe(true);
  });
});
