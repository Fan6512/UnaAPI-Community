// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { NextRequest } from "next/server";
import { POST } from "@/app/api/auth/login/route";

function request(origin: string | null, contentType = "application/json") {
  const headers: Record<string, string> = { "content-type": contentType };
  if (origin) headers.origin = origin;
  return new NextRequest("http://admin.local/admin/api/auth/login", { method: "POST", headers, body: JSON.stringify({ email: "admin@una.test", password: "SecretPass123" }) });
}

describe("admin login BFF", () => {
  beforeEach(() => { process.env.ADMIN_ORIGIN = "http://admin.local"; process.env.ADMIN_COOKIE_SECURE = "false"; vi.stubGlobal("fetch", vi.fn()); });
  afterEach(() => { vi.unstubAllGlobals(); delete process.env.ADMIN_ORIGIN; });

  it("rejects missing Origin before upstream", async () => {
    const response = await POST(request(null));
    expect(response.status).toBe(403);
    expect(fetch).not.toHaveBeenCalled();
  });

  it("stores raw challenge only in an HttpOnly /admin cookie", async () => {
    vi.mocked(fetch).mockResolvedValue(new Response(JSON.stringify({ challenge_token: "raw-challenge", stage: "mfa_verification", expires_in: 300 }), { status: 200, headers: { "content-type": "application/json" } }));
    const response = await POST(request("http://admin.local"));
    expect(response.status).toBe(200);
    expect(await response.json()).toEqual({ stage: "mfa_verification", expires_in: 300 });
    const cookie = response.headers.get("set-cookie") || "";
    expect(cookie).toContain("una_admin_challenge=raw-challenge");
    expect(cookie).toContain("Path=/admin");
    expect(cookie.toLowerCase()).toContain("httponly");
    expect(cookie).not.toContain("una_access");
  });
});
