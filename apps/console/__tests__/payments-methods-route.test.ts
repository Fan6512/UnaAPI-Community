// @vitest-environment node
import { createHmac } from "node:crypto";
import { afterEach, expect, it, vi } from "vitest";
import { NextRequest } from "next/server";
import { GET } from "@/app/api/payments/methods/route";

const request = (cookie = "una_access=test-access") => new NextRequest("http://console.test/api/payments/methods", {
  headers: { cookie, "x-request-id": "methods-test", "user-agent": "test-agent" },
});
afterEach(() => { vi.unstubAllGlobals(); vi.unstubAllEnvs(); });

it("returns the unified 401 without contacting upstream when the access cookie is missing or empty", async () => {
  const fetcher = vi.fn();
  vi.stubGlobal("fetch", fetcher);
  for (const cookie of ["", "una_access=", "una_refresh=refresh-only"]) {
    const response = await GET(request(cookie));
    expect(response.status).toBe(401);
    expect(await response.json()).toEqual({ code: "INVALID_TOKEN", message: "登录已过期" });
  }
  expect(fetcher).not.toHaveBeenCalled();
});

it("forwards through the real authorized proxy with signed metadata and timeout", async () => {
  vi.stubEnv("BUSINESS_API_URL", "http://127.0.0.1:18787");
  const secret = "test-only-metadata-secret-32-characters";
  vi.stubEnv("BFF_METADATA_SECRET", secret);
  vi.stubEnv("TRUST_PROXY_CLIENT_IP", "false");
  const payload = { methods: ["alipay"] };
  const fetcher = vi.fn().mockResolvedValue(Response.json(payload));
  vi.stubGlobal("fetch", fetcher);
  const response = await GET(request());
  expect(response.status).toBe(200);
  expect(await response.json()).toEqual(payload);
  expect(fetcher).toHaveBeenCalledTimes(1);
  const [url, init] = fetcher.mock.calls[0];
  expect(String(url)).toBe("http://127.0.0.1:18787/api/v1/payments/methods");
  expect(init.method).toBe("GET");
  expect(init.body).toBeUndefined();
  expect(init.signal).toBeInstanceOf(AbortSignal);
  expect(init.headers.authorization).toBe("Bearer test-access");
  const canonical = [init.headers["x-una-metadata-timestamp"], "methods-test", "", "test-agent", ""].join("\n");
  expect(init.headers["x-una-metadata-signature"]).toBe(createHmac("sha256", secret).update(canonical).digest("hex"));
});

it("preserves upstream authentication failure and removes extra error fields", async () => {
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(Response.json({ code: "INVALID_TOKEN", message: "登录已过期", details: "private upstream details" }, { status: 401 })));
  const response = await GET(request());
  expect(response.status).toBe(401);
  expect(await response.json()).toEqual({ code: "INVALID_TOKEN", message: "登录已过期" });
});

it("returns a sanitized unavailable response on transport failure", async () => {
  vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new Error("private transport details")));
  const response = await GET(request());
  expect(response.status).toBe(503);
  expect(await response.json()).toEqual({ code: "BUSINESS_API_UNAVAILABLE", message: "支付服务暂时不可用" });
});
