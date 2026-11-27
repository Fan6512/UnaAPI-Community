// @vitest-environment node
import { afterEach, expect, it, vi } from "vitest";
import { NextRequest } from "next/server";
import { POST } from "@/app/api/public/recharge/[operation]/route";

afterEach(() => { vi.unstubAllGlobals(); vi.unstubAllEnvs(); });
const context = (operation = "resolve") => ({ params: Promise.resolve({ operation }) });
const request = (body: unknown, origin = "http://console.test", contentType = "application/json") => new NextRequest("http://console.test/api/public/recharge/resolve", { method: "POST", headers: { origin, "content-type": contentType, cookie: "una_access=must-not-forward", authorization: "Bearer browser-spoof", "x-real-ip": "203.0.113.99", "x-forwarded-for": "203.0.113.88" }, body: JSON.stringify(body) });

it("allows anonymous resolve through an explicit public allowlist, strips PII and does not forward browser auth or spoofed IP", async () => {
  vi.stubEnv("TRUST_PROXY_CLIENT_IP", "false");
  vi.stubEnv("BFF_METADATA_SECRET", "synthetic-32-char-metadata-secret!");
  const fetcher = vi.fn().mockResolvedValue(Response.json({ recipient: "a***", methods: ["scan"], min_amount: 100, max_amount: 9_999_999_999, user_id: "private-id", email: "private@example.test" }));
  vi.stubGlobal("fetch", fetcher);
  const response = await POST(request({ code: "UNA-7K2M-9Q4X-B3TD" }), context());
  expect(response.status).toBe(200);
  expect(await response.json()).toEqual({ recipient: "a***", methods: ["scan"], min_amount: 100, max_amount: 9_999_999_999 });
  const [url, init] = fetcher.mock.calls[0];
  expect(String(url)).toMatch(/\/api\/v1\/public\/recharge\/resolve$/);
  expect(init.headers.authorization).toBeUndefined();
  expect(init.headers.cookie).toBeUndefined();
  expect(init.headers["x-una-client-ip"]).toBe("");
  expect(init.headers["x-forwarded-for"]).toBeUndefined();
  expect(response.headers.get("cache-control")).toContain("no-store");
});

it("rejects cross origin, non JSON, unknown operations, excessive bodies and missing order credentials before upstream", async () => {
  const fetcher = vi.fn(); vi.stubGlobal("fetch", fetcher);
  expect((await POST(request({ code: "x" }, "http://evil.test"), context())).status).toBe(403);
  expect((await POST(request({ code: "x" }, "http://console.test", "text/plain"), context())).status).toBe(415);
  expect((await POST(request({ code: "x" }), context("cancel"))).status).toBe(404);
  expect((await POST(request({ code: "x".repeat(17000) }), context())).status).toBe(413);
  expect((await POST(request({ order_no: "M1234567890123456789" }), context("status"))).status).toBe(400);
  expect(fetcher).not.toHaveBeenCalled();
});

it("requires strict order arguments and strips private order facts from responses", async () => {
  const order = { order_no: "M1234567890123456789", payment_method: "", amount: 100, status: "pending", payment_url: "https://synthetic.test/pay" };
  const fetcher = vi.fn().mockResolvedValue(Response.json({ order: { ...order, user_id: "secret", transaction_id: "private" }, status_token: "a".repeat(64) }, { status: 201 }));
  vi.stubGlobal("fetch", fetcher);
  expect((await POST(request({ code: "code", amount: 100, user_id: "recipient-spoof" }), context("orders"))).status).toBe(400);
  const response = await POST(request({ code: "7K2M9Q4XB3TD", amount: 100 }), context("orders"));
  expect(response.status).toBe(201);
  expect(await response.json()).toEqual({ order, status_token: "a".repeat(64) });
});
