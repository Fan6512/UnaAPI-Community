// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { NextRequest } from "next/server";
import { POST as createChannel } from "@/app/api/channels/batch/preview/route";
import { PUT as rotateCredential } from "@/app/api/channels/[channel]/credential/route";
import { GET as listModels } from "@/app/api/channels/[channel]/models/route";
import { POST as adoptLegacy } from "@/app/api/channels/[channel]/adopt-legacy/route";
import { POST as confirmImage } from "@/app/api/channels/[channel]/mappings/[mapping]/route";

const channelID = "11111111111111111111111111111111";
const validBody = {
  name: "CMCC Primary",
  provider: "cmcc",
  adapter_type: "openai-compatible",
  base_url: "https://api.example.com",
  region: "cn-north",
  settings: { group: "default" },
  default_priority: 100,
  default_weight: 1,
  status: "active",
  credential: "upstream-secret",
  reason: "创建渠道",
};
function request(url: string, method: string, body: unknown) {
  return new NextRequest(url, {
    method,
    headers: {
      origin: "http://admin.local",
      "content-type": "application/json",
      cookie: "una_admin_access=admin-token",
      "x-idempotency-key": "u2-preview-channel-0001",
    },
    body: JSON.stringify(url.endsWith("/channels") ? { reason: validBody.reason, items: [{ item_id: "one", credential: (body as typeof validBody).credential, channel: Object.fromEntries(Object.entries(body as typeof validBody).filter(([key]) => !["credential", "reason"].includes(key))) }] } : body),
  });
}

describe("admin channel BFF", () => {
  it("forwards the image review with an explicit idempotency key and preserves the publication gate", async () => {
    const mapping = "22222222222222222222222222222222";
    const url = `http://admin.local/admin/api/channels/${channelID}/mappings/${mapping}`;
    const context = { params: Promise.resolve({ channel: channelID, mapping }) };
    const body = {
      model: "review-image", expected_version: 4, expected_pricing_revision: 2,
      expected_channel_version: 3, expected_credential_version: 1, procurement_price: "0.100000",
      price_source: "account price sheet", rules_source: "fixed-size price sheet", capability_source: "model sizing rules",
      contract_version: "v1", effective_from: "2026-11-23T00:00:00Z", all_allowed_sizes_confirmed: true, reason: "review receipt",
    };
    let result = await confirmImage(request(url, "POST", { ...body, adapter_attestation: "caller-proof" }), context);
    expect(result.status).toBe(400);
    expect(fetch).not.toHaveBeenCalled();
    vi.mocked(fetch).mockResolvedValue(Response.json({ code: "IMAGE_PUBLICATION_UNAVAILABLE" }, { status: 409 }));
    result = await confirmImage(request(url, "POST", body), context);
    const [upstreamURL, init] = vi.mocked(fetch).mock.calls[0];
    expect(upstreamURL).toBe(`http://127.0.0.1:8081/api/v1/admin/channels/mappings/confirm-image?id=${mapping}`);
    expect(JSON.parse(String(init?.body))).toEqual({ ...body, channel_id: channelID });
    expect(new Headers(init?.headers).get("x-idempotency-key")).toBe("u2-preview-channel-0001");
    expect(result.status).toBe(409);
  });
  it("forwards bounded legacy adoption through the existing authenticated BFF", async () => {
    const body = { mapping_id: channelID, expected_version: 1, expected_mapping_version: 1, remote_channel_id: 99, reason: "接管历史渠道" };
    vi.mocked(fetch).mockResolvedValue(new Response(JSON.stringify({ data: { id: channelID } }), { headers: { "content-type": "application/json" } }));
    const response = await adoptLegacy(request(`http://admin.local/admin/api/channels/${channelID}/adopt-legacy`, "POST", body), { params: Promise.resolve({ channel: channelID }) });
    expect(response.status).toBe(200);
    const [url, init] = vi.mocked(fetch).mock.calls[0];
    expect(url).toBe(`http://127.0.0.1:8081/api/v1/admin/channels/adopt-legacy?id=${channelID}`);
    expect(init?.method).toBe("POST");
    expect(JSON.parse(String(init?.body))).toEqual(body);
    expect(new Headers(init?.headers).get("Authorization")).toBe("Bearer admin-token");
  });
  it("rejects adoption without session or with caller-supplied proof/schema", async () => {
    const context = { params: Promise.resolve({ channel: channelID }) };
    const missing = await adoptLegacy(new NextRequest("http://admin.local/admin/api/channels/x/adopt-legacy", { method: "POST" }), context);
    expect(missing.status).toBe(401);
    const invalid = await adoptLegacy(request("http://admin.local/admin/api/channels/x/adopt-legacy", "POST", { mapping_id: channelID, expected_version: 1, expected_mapping_version: 1, remote_channel_id: 99, reason: "接管渠道", schema: "foreign", verified: true }), context);
    expect(invalid.status).toBe(400);
    expect(fetch).not.toHaveBeenCalled();
  });
  it("protects model discovery and forwards only the managed channel ID", async () => {
    const context = { params: Promise.resolve({ channel: channelID }) };
    const denied = await listModels(new NextRequest("http://admin.local/admin/api/channels/x/models"), context);
    expect(denied.status).toBe(401);
    expect(fetch).not.toHaveBeenCalled();
    vi.mocked(fetch).mockResolvedValue(new Response(JSON.stringify({ data: ["text-a"] }), { headers: { "content-type": "application/json" } }));
    const response = await listModels(new NextRequest("http://admin.local/admin/api/channels/x/models", { headers: { cookie: "una_admin_access=admin-token" } }), context);
    expect(response.status).toBe(200);
    expect(vi.mocked(fetch).mock.calls[0][0]).toBe(`http://127.0.0.1:8081/api/v1/admin/channels/models?id=${channelID}`);
    expect(vi.mocked(fetch).mock.calls[0][1]?.method).toBe("GET");
  });
  beforeEach(() => {
    process.env.ADMIN_ORIGIN = "http://admin.local";
    vi.stubGlobal("fetch", vi.fn());
  });
  afterEach(() => {
    vi.unstubAllGlobals();
    delete process.env.ADMIN_ORIGIN;
  });
  it("forwards channel creation only to the explicit batch-preview Business API path", async () => {
    vi.mocked(fetch).mockResolvedValue(
      new Response(JSON.stringify({ data: { id: channelID } }), {
        status: 201,
        headers: { "content-type": "application/json" },
      }),
    );
    const response = await createChannel(
      request("http://admin.local/admin/api/channels", "POST", validBody),
    );
    expect(response.status).toBe(201);
    const [url, init] = vi.mocked(fetch).mock.calls[0];
    expect(url).toBe("http://127.0.0.1:8081/api/v1/admin/channels/batch/preview");
    expect(init?.method).toBe("POST");
    expect(JSON.parse(String(init?.body))).toMatchObject({ reason: validBody.reason, items: [{ item_id: "one", credential: validBody.credential, channel: { name: validBody.name, base_url: validBody.base_url } }] });
  });
  it("rejects unsafe or malformed channel input before forwarding", async () => {
    const response = await createChannel(
      request("http://admin.local/admin/api/channels", "POST", {
        ...validBody,
        base_url: "file:///etc/passwd",
      }),
    );
    expect(response.status).toBe(400);
    expect(fetch).not.toHaveBeenCalled();
  });
  it("uses PUT only for the explicit credential rotation path", async () => {
    vi.mocked(fetch).mockResolvedValue(
      new Response(JSON.stringify({ data: { id: channelID } }), {
        status: 200,
        headers: { "content-type": "application/json" },
      }),
    );
    const response = await rotateCredential(
      request(
        `http://admin.local/admin/api/channels/${channelID}/credential`,
        "PUT",
        {
          credential: "rotated-secret",
          expected_version: 1,
          reason: "轮换凭据",
        },
      ),
      { params: Promise.resolve({ channel: channelID }) },
    );
    expect(response.status).toBe(200);
    const [url, init] = vi.mocked(fetch).mock.calls[0];
    expect(url).toBe(
      `http://127.0.0.1:8081/api/v1/admin/channels/credential?id=${channelID}`,
    );
    expect(init?.method).toBe("PUT");
  });
});
