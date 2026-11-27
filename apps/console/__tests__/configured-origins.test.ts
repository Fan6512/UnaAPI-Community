// @vitest-environment node
import { afterEach, expect, it, vi } from "vitest";
import { NextRequest } from "next/server";
import { POST } from "@/app/api/auth/login/route";

afterEach(() => { vi.unstubAllEnvs(); vi.unstubAllGlobals(); });

it.each([
  ["https://unaapi.com", 200],
  ["https://www.unaapi.com", 200],
  ["https://evil.example", 403],
  ["https://unaapi.com.evil.example", 403],
  ["https://other.unaapi.com", 403],
  ["http://unaapi.com", 403],
  ["https://unaapi.com:8443", 403],
  [null, 403],
])("enforces configured public origins on login: %s", async (origin, status) => {
  vi.stubEnv("CONSOLE_ORIGIN", "https://www.unaapi.com");
  vi.stubEnv("CONSOLE_ALLOWED_ORIGINS", "https://unaapi.com, https://www.unaapi.com");
  const fetcher = vi.fn().mockResolvedValue(Response.json({ access_token: "test-access", refresh_token: "test-refresh", expires_in: 3600 }));
  vi.stubGlobal("fetch", fetcher);
  const response = await POST(new NextRequest("http://console.internal/api/auth/login", {
    method: "POST",
    headers: { "Content-Type": "application/json", ...(origin ? { origin } : {}) },
    body: JSON.stringify({ email: "test@example.com", password: "Test-only-password-123" }),
  }));
  expect(response.status).toBe(status);
  expect(fetcher).toHaveBeenCalledTimes(status === 200 ? 1 : 0);
});

it("keeps the single configured origin when the optional list is empty", async () => {
  vi.stubEnv("CONSOLE_ORIGIN", "https://www.unaapi.com");
  vi.stubEnv("CONSOLE_ALLOWED_ORIGINS", "");
  const fetcher = vi.fn(); vi.stubGlobal("fetch", fetcher);
  const response = await POST(new NextRequest("https://unaapi.com/api/auth/login", {
    method: "POST", headers: { origin: "https://unaapi.com", "Content-Type": "application/json" },
    body: JSON.stringify({ email: "test@example.com", password: "Test-only-password-123" }),
  }));
  expect(response.status).toBe(403);
  expect(fetcher).not.toHaveBeenCalled();
});
