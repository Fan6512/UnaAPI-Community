// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { NextRequest } from "next/server";
import { POST } from "@/app/api/keys/[id]/consume/route";

const KEY_ID = "a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6";
const CANARY = "sk-una-CanaryCanaryCanaryCanaryCanaryCanaryCanary0";

function makeRequest(withCookie = true, origin: string | null = "http://console.local") {
  const headers: Record<string, string> = {};
  if (withCookie) headers.cookie = "una_access=test-access-token";
  if (origin !== null) headers.origin = origin;
  return new NextRequest(`http://console.local/api/keys/${KEY_ID}/consume`, {
    method: "POST",
    headers,
  });
}
function ctx(id: string = KEY_ID) {
  return { params: Promise.resolve({ id }) };
}
function upstream(status: number, body: unknown) {
  return Promise.resolve(new Response(JSON.stringify(body), { status, headers: { "content-type": "application/json" } }));
}

describe("POST /api/keys/[id]/consume", () => {
  beforeEach(() => {
    vi.stubGlobal("fetch", vi.fn());
  });
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("returns 403 without an Origin header and never calls upstream", async () => {
    const response = await POST(makeRequest(true, null), ctx());
    expect(response.status).toBe(403);
    expect((await response.json()).code).toBe("INVALID_ORIGIN");
    expect(fetch).not.toHaveBeenCalled();
  });

  it("returns 403 for a cross-origin request and never calls upstream", async () => {
    const response = await POST(makeRequest(true, "http://evil.example"), ctx());
    expect(response.status).toBe(403);
    expect((await response.json()).code).toBe("INVALID_ORIGIN");
    expect(fetch).not.toHaveBeenCalled();
  });

  it("returns 401 without session cookie and never calls upstream", async () => {
    const response = await POST(makeRequest(false), ctx());
    expect(response.status).toBe(401);
    expect(fetch).not.toHaveBeenCalled();
  });

  it("rejects malformed key ids", async () => {
    const response = await POST(makeRequest(), ctx("not-a-key-id"));
    expect(response.status).toBe(400);
    expect(fetch).not.toHaveBeenCalled();
  });

  it("passes through a valid one-time secret with full no-store headers", async () => {
    vi.mocked(fetch).mockReturnValueOnce(upstream(200, { key: CANARY, message: "请立即复制" }));
    const response = await POST(makeRequest(), ctx());
    expect(response.status).toBe(200);
    const body = await response.json();
    expect(body.key).toBe(CANARY);
    expect(response.headers.get("Cache-Control")).toBe("no-store, no-cache, must-revalidate");
    expect(response.headers.get("Pragma")).toBe("no-cache");
    expect(response.headers.get("Referrer-Policy")).toBe("no-referrer");
    expect(response.headers.get("X-Content-Type-Options")).toBe("nosniff");
    const upstreamUrl = vi.mocked(fetch).mock.calls[0][0];
    expect(String(upstreamUrl)).toContain(`/api/v1/api-keys/${KEY_ID}/secret/consume`);
  });

  it("fails closed on 200 with an invalid body and does not echo it", async () => {
    vi.mocked(fetch).mockReturnValueOnce(upstream(200, { key: 12345, debug: "raw-material" }));
    const response = await POST(makeRequest(), ctx());
    expect(response.status).toBe(502);
    const text = await response.text();
    expect(text).toContain("INVALID_UPSTREAM_RESPONSE");
    expect(text).not.toContain("raw-material");
    expect(text).not.toContain("12345");
  });

  it("passes through 409 conflict with sanitized envelope only", async () => {
    vi.mocked(fetch).mockReturnValueOnce(upstream(409, { code: "API_KEY_CONFLICT", message: "当前状态不允许该操作", internal: "leak" }));
    const response = await POST(makeRequest(), ctx());
    expect(response.status).toBe(409);
    const body = await response.json();
    expect(body).toEqual({ code: "API_KEY_CONFLICT", message: "当前状态不允许该操作" });
  });

  it("passes through 410 expired and 202 recovery", async () => {
    vi.mocked(fetch).mockReturnValueOnce(upstream(410, { code: "SECRET_DELIVERY_EXPIRED", message: "已过期" }));
    expect((await POST(makeRequest(), ctx())).status).toBe(410);
    vi.mocked(fetch).mockReturnValueOnce(upstream(202, { code: "SECRET_RECOVERY_PENDING", message: "恢复中" }));
    const recovery = await POST(makeRequest(), ctx());
    expect(recovery.status).toBe(202);
    expect((await recovery.json()).code).toBe("SECRET_RECOVERY_PENDING");
  });

  it("returns 503 BUSINESS_API_UNAVAILABLE when upstream is unreachable", async () => {
    vi.mocked(fetch).mockRejectedValueOnce(new Error("connect ECONNREFUSED"));
    const response = await POST(makeRequest(), ctx());
    expect(response.status).toBe(503);
    expect((await response.json()).code).toBe("BUSINESS_API_UNAVAILABLE");
  });
});
