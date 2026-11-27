// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { NextRequest } from "next/server";
import { readPrincipal } from "@/lib/admin-types";
import { POST as verifyMFA } from "@/app/api/auth/mfa/verify/route";
import { POST as refresh } from "@/app/api/auth/refresh/route";

const principal = { user_id: "1".repeat(32), email: "test@example.com", role: "viewer", assurance: "mfa", authenticated_at: "2026-10-11T00:00:00Z" };
describe("current Admin session contract", () => {
  beforeEach(() => {
    process.env.ADMIN_ORIGIN = "http://admin.local";
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(JSON.stringify({
      access_token: "test-access", refresh_token: "test-refresh", expires_in: 900, token_type: "Bearer", principal,
    }), { status: 200 })));
  });
  afterEach(() => { vi.unstubAllGlobals(); delete process.env.ADMIN_ORIGIN; });
  it("accepts admin and viewer principals and rejects retired or unknown roles", () => {
    expect(readPrincipal(principal)?.role).toBe("viewer");
    expect(readPrincipal({ ...principal, role: "admin" })?.role).toBe("admin");
    for (const role of ["operator", "user", "unknown"]) expect(readPrincipal({ ...principal, role })).toBeNull();
  });
  it.each([
    ["MFA", verifyMFA, "una_admin_challenge=test-challenge", { code: "123456" }],
    ["refresh", refresh, "una_admin_refresh=test-refresh", {}],
  ] as const)("keeps viewer %s sessions in HttpOnly Admin cookies", async (_, handler, cookie, body) => {
    const response = await handler(new NextRequest("http://admin.local/admin/api/auth/verify", {
      method: "POST", headers: { origin: "http://admin.local", "content-type": "application/json", cookie }, body: JSON.stringify(body),
    }));
    expect(response.status).toBe(200);
    expect(await response.json()).toEqual({ principal });
    const cookies = response.headers.get("set-cookie") || "";
    expect(cookies).toContain("una_admin_access=test-access");
    expect(cookies).toContain("Path=/admin");
    expect(cookies.toLowerCase()).toContain("httponly");
  });
});
