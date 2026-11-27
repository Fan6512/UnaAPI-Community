// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { NextRequest } from "next/server";
import { GET as listUsers } from "@/app/api/users/route";
import { POST as adjustWallet } from "@/app/api/users/[user]/wallet/adjust/route";
import { PATCH as changeRole } from "@/app/api/users/[user]/role/route";
const userID = "11111111111111111111111111111111";
function req(url: string, method = "GET", body?: unknown) {
  return new NextRequest(url, {
    method,
    headers: {
      origin: "http://admin.local",
      cookie: "una_admin_access=admin-token",
      ...(body
        ? {
            "content-type": "application/json",
            "x-idempotency-key": "1234567890abcdef",
          }
        : {}),
    },
    body: body ? JSON.stringify(body) : undefined,
  });
}
describe("admin users BFF", () => {
  beforeEach(() => {
    process.env.ADMIN_ORIGIN = "http://admin.local";
    vi.stubGlobal(
      "fetch",
      vi
        .fn()
        .mockResolvedValue(
          new Response(JSON.stringify({ data: { items: [] } }), {
            status: 200,
            headers: { "content-type": "application/json" },
          }),
        ),
    );
  });
  afterEach(() => {
    vi.unstubAllGlobals();
    delete process.env.ADMIN_ORIGIN;
  });
  it("forwards only bounded user filters", async () => {
    const r = await listUsers(
      req(
        "http://admin.local/admin/api/users?status=active&page=2&raw=password",
      ),
    );
    expect(r.status).toBe(200);
    const [url, init] = vi.mocked(fetch).mock.calls[0];
    expect(url).toBe(
      "http://127.0.0.1:8081/api/v1/admin/users?page=2&status=active",
    );
    expect(init?.method).toBe("GET");
  });
  it("forwards Decimal wallet adjustment with idempotency", async () => {
    const r = await adjustWallet(
      req(
        `http://admin.local/admin/api/users/${userID}/wallet/adjust`,
        "POST",
        { amount: "-1.2500", reason: "人工扣减" },
      ),
      { params: Promise.resolve({ user: userID }) },
    );
    expect(r.status).toBe(200);
    const [url, init] = vi.mocked(fetch).mock.calls[0];
    expect(url).toBe("http://127.0.0.1:8081/api/v1/admin/users/wallet/adjust");
    expect(init?.headers).toMatchObject({
      "x-idempotency-key": "1234567890abcdef",
    });
    expect(JSON.parse(String(init?.body))).toEqual({
      id: userID,
      amount: "-1.2500",
      reason: "人工扣减",
    });
  });
  it("rejects malformed amount before forwarding", async () => {
    const r = await adjustWallet(
      req(
        `http://admin.local/admin/api/users/${userID}/wallet/adjust`,
        "POST",
        { amount: "NaN", reason: "人工扣减" },
      ),
      { params: Promise.resolve({ user: userID }) },
    );
    expect(r.status).toBe(400);
    expect(fetch).not.toHaveBeenCalled();
  });
  it("does not allocate retired operators through the user role endpoint", async () => {
    const r = await changeRole(req(`http://admin.local/admin/api/users/${userID}/role`, "PATCH", {
      expected_token_version: 1, role: "operator", reason: "角色测试",
    }), { params: Promise.resolve({ user: userID }) });
    expect(r.status).toBe(400);
    expect(fetch).not.toHaveBeenCalled();
  });
});
