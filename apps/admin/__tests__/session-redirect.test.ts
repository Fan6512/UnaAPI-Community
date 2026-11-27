// @vitest-environment node
import { beforeEach, describe, expect, it, vi } from "vitest";
vi.mock("server-only", () => ({}));
vi.mock("next/headers", () => ({
  cookies: async () => ({ get: () => ({ value: "test-access" }) }),
  headers: async () => new Headers({ "x-admin-path": "/admin/settings" }),
}));
vi.mock("next/navigation", () => ({ redirect: vi.fn((path: string) => { throw new Error(`redirect:${path}`); }) }));
vi.mock("@/lib/admin-proxy", () => ({ forwardAdmin: vi.fn() }));
import { forwardAdmin } from "@/lib/admin-proxy";
import { requireAdminPrincipal } from "@/lib/session";

const principal = { user_id: "1".repeat(32), email: "test@example.com", role: "viewer", assurance: "mfa", authenticated_at: "2026-10-11T00:00:00Z" };
describe("Admin page redirects", () => {
  beforeEach(() => { vi.clearAllMocks(); });
  it("redirects viewers away from privileged pages without reporting an outage", async () => {
    vi.mocked(forwardAdmin).mockResolvedValue({ response: new Response(), payload: { principal } });
    await expect(requireAdminPrincipal("admin")).rejects.toThrow("redirect:/dashboard");
  });
  it("refreshes an invalid session without reporting an outage", async () => {
    vi.mocked(forwardAdmin).mockResolvedValue({ response: new Response(null, { status: 401 }), payload: {} });
    await expect(requireAdminPrincipal()).rejects.toThrow("redirect:/api/auth/session?return=%2Fadmin%2Fsettings");
  });
  it("keeps the outage path for an upstream transport failure", async () => {
    vi.mocked(forwardAdmin).mockRejectedValue(new Error("transport failure"));
    await expect(requireAdminPrincipal()).rejects.toThrow("redirect:/service-unavailable");
  });
});
