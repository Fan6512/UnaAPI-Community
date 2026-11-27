// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { NextRequest } from "next/server";
import { forwardAuth, forwardAuthorized, forwardPublicOAuth, parseConsoleJSON } from "@/lib/auth-proxy";

const req = (headers: Record<string, string> = {}, body?: string) => new NextRequest("http://console.local/api/auth/login", {
  method: "POST", headers: { origin: "http://console.local", ...(body !== undefined ? { "content-type": "application/json" } : {}), ...headers }, body,
});

describe("auth proxy contract", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("rejects paths outside the explicit allowlist", async () => {
    await expect(forwardAuth("/api/v1/admin/users", {}, req())).rejects.toThrow("allowlisted");
  });

  it("enforces allowlisted methods and query keys", async () => {
    vi.stubGlobal("fetch", vi.fn());
    await expect(forwardAuthorized("/api/v1/referral/daily-settlements", "POST", "token")).rejects.toThrow("allowlisted");
    await expect(forwardAuthorized("/api/v1/referral/daily-settlements?user_id=other", "GET", "token")).rejects.toThrow("allowlisted");
    await expect(forwardAuthorized("/api/v1/agent/withdrawals", "GET", "token")).rejects.toThrow("allowlisted");
    await expect(forwardAuthorized("/api/v1/agent/withdrawals", "POST", "token")).rejects.toThrow("allowlisted");
    await expect(forwardAuthorized("/api/v1/referral/ledger/promo?limit=20", "GET", "token")).rejects.toThrow("allowlisted");
    await expect(forwardAuthorized("/api/v1/referral/releases?limit=20", "GET", "token")).rejects.toThrow("allowlisted");
    expect(fetch).not.toHaveBeenCalled();
  });

  it("rejects BUSINESS_API_URL with path or credentials", async () => {
    const old = process.env.BUSINESS_API_URL;
    try {
      process.env.BUSINESS_API_URL = "https://user:pass@example.test/api";
      await expect(forwardAuth("/api/v1/auth/login", {}, req())).rejects.toThrow("BUSINESS_API_URL");
    } finally {
      if (old === undefined) delete process.env.BUSINESS_API_URL; else process.env.BUSINESS_API_URL = old;
    }
  });

  it("converts oversized upstream responses to a fixed error", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(JSON.stringify({ message: "x".repeat(300_000) }), { status: 200 })));
    const { payload } = await forwardAuth("/api/v1/auth/login", {}, req());
    expect(payload).toEqual({ code: "INVALID_UPSTREAM_RESPONSE", message: "Business API 返回了无效响应" });
  });

  it("sanitizes upstream error details", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(JSON.stringify({ code: "SQL_INTERNAL", message: "secret stack", details: "raw" }), { status: 500 })));
    const { payload } = await forwardAuth("/api/v1/auth/login", {}, req());
    expect(payload).toEqual({ code: "SQL_INTERNAL", message: "secret stack" });
  });

  it("uses the public OAuth proxy and filters query keys", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(JSON.stringify({ url: "https://wechat.example/oauth" }), { status: 200 })));
    await forwardPublicOAuth("/api/v1/auth/wechat/start", new URLSearchParams("return=/console&evil=secret"), req());
    expect(vi.mocked(fetch).mock.calls[0][0].toString()).toContain("return=%2Fconsole");
    expect(vi.mocked(fetch).mock.calls[0][0].toString()).not.toContain("evil");
  });

  it("enforces origin, content type, JSON syntax, and body size", async () => {
    const valid = await parseConsoleJSON(req({}, "{}")); expect("data" in valid && valid.data).toEqual({});
    const invalidOrigin = await parseConsoleJSON(new NextRequest("http://console.local", { method: "POST", headers: { origin: "http://evil", "content-type": "application/json" }, body: "{}" })); expect("response" in invalidOrigin && invalidOrigin.response.status).toBe(403);
    const invalidType = await parseConsoleJSON(req({ "content-type": "text/plain" }, "{}")); expect("response" in invalidType && invalidType.response.status).toBe(415);
    const invalidJSON = await parseConsoleJSON(req({ "content-type": "application/json" }, "{")); expect("response" in invalidJSON && invalidJSON.response.status).toBe(400);
    const oversized = await parseConsoleJSON(req({ "content-type": "application/json" }, "x".repeat(17 * 1024))); expect("response" in oversized && oversized.response.status).toBe(413);
  });
});
