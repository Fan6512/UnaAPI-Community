// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { NextRequest } from "next/server";
import { POST as previewChannels } from "@/app/api/channels/batch/preview/route";
import { POST as applyChannels } from "@/app/api/channels/batch/route";
const key = "batch-test-key-123456";
const channel = { name: "account-a", provider: "synthetic", adapter_type: "openai-compatible", base_url: "https://example.com", region: "", settings: {}, default_priority: 1, default_weight: 1, status: "active" };
const body = { reason: "合成账号导入", items: [{ item_id: "account-1", channel, credential: "synthetic-not-a-real-key" }] };
function req(body: unknown, headers: Record<string, string> = {}) { return new NextRequest("http://admin.local/admin/api/channels/batch", { method: "POST", headers: { origin: "http://admin.local", "content-type": "application/json", cookie: "una_admin_access=synthetic-session", "x-idempotency-key": key, ...headers }, body: JSON.stringify(body) }); }
beforeEach(() => { process.env.ADMIN_ORIGIN = "http://admin.local"; vi.stubGlobal("fetch", vi.fn().mockImplementation(() => Promise.resolve(new Response(JSON.stringify({ data: { preview_hash: "f".repeat(64), items: [] } }))))); });
afterEach(() => { vi.unstubAllGlobals(); delete process.env.ADMIN_ORIGIN; });
describe("bounded authenticated batch BFF", () => {
  it("forwards only the two exact paths, retaining one supplied idempotency key", async () => {
    for (const [handler, payload, path] of [[previewChannels, body, "batch/preview"], [applyChannels, { ...body, preview_hash: "f".repeat(64) }, "batch"]] as const) {
      const response = await handler(req(payload));
      expect(response.status).toBe(200);
      expect(response.headers.get("cache-control")).toContain("no-store");
      const [url, init] = vi.mocked(fetch).mock.calls.at(-1)!;
      expect(url).toBe(`http://127.0.0.1:8081/api/v1/admin/channels/${path}`);
      expect(new Headers(init?.headers).get("x-idempotency-key")).toBe(key);
      expect(new Headers(init?.headers).get("authorization")).toBe("Bearer synthetic-session");
      expect(JSON.parse(String(init?.body))).toEqual(payload);
    }
  });
  it("rejects absent session, cross origin, unknown item fields and missing preview", async () => {
    expect((await previewChannels(req(body, { cookie: "" }))).status).toBe(401);
    expect((await previewChannels(req(body, { origin: "https://foreign.example" }))).status).toBe(403);
    expect((await previewChannels(req({ ...body, items: [{ ...body.items[0], token_owner: "other" }] }))).status).toBe(400);
    expect((await applyChannels(req(body))).status).toBe(400);
    expect((await previewChannels(req(body, { "x-idempotency-key": "" }))).status).toBe(400);
    expect(fetch).not.toHaveBeenCalled();
  });
  it("identifies Business API transport failures without leaking credentials or infrastructure", async () => {
    const consoleSpy = vi.spyOn(console, "error").mockImplementation(() => {});
    try {
      for (const [failure, diagnostic] of [
        [Object.assign(new Error("synthetic-not-a-real-key"), { cause: { code: "ECONNREFUSED" } }), "connection"],
        [Object.assign(new Error("synthetic-not-a-real-key"), { name: "TimeoutError" }), "timeout"],
      ] as const) {
        vi.mocked(fetch).mockRejectedValueOnce(failure);
        const response = await previewChannels(req(body));
        expect(response.status).toBe(503);
        const payload = await response.json();
        expect(payload).toMatchObject({ code: "BUSINESS_API_UNAVAILABLE", diagnostic });
        expect(response.headers.get("x-request-id")).toMatch(/^[a-f0-9]{32}$/);
        const publicText = JSON.stringify(payload);
        expect(publicText).not.toContain(body.items[0].credential);
        expect(publicText).not.toContain("127.0.0.1");
        expect(JSON.stringify(consoleSpy.mock.calls)).not.toContain(body.items[0].credential);
      }
    } finally {
      consoleSpy.mockRestore();
    }
  });
  it("bounds items and byte length without echoing credentials", async () => {
    expect((await previewChannels(req({ ...body, items: Array(101).fill(body.items[0]) }))).status).toBe(400);
    const response = await previewChannels(req(body, { "content-length": String(2 * 1024 * 1024 + 1) }));
    expect(response.status).toBe(413);
    expect(await response.text()).not.toContain(body.items[0].credential);
    expect(fetch).not.toHaveBeenCalled();
  });
  it("preserves backend role/step-up denial and never retries unknown writes", async () => {
    vi.mocked(fetch).mockResolvedValueOnce(new Response(JSON.stringify({ code: "ADMIN_STEP_UP_REQUIRED", message: "请验证" }), { status: 403 }));
    expect((await applyChannels(req({ ...body, preview_hash: "f".repeat(64) }))).status).toBe(403);
    vi.mocked(fetch).mockRejectedValueOnce(new Error("timeout"));
    expect((await applyChannels(req({ ...body, preview_hash: "f".repeat(64) }))).status).toBe(503);
    expect(fetch).toHaveBeenCalledTimes(2);
  });
});
