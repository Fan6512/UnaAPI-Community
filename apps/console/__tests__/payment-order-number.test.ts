// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { NextRequest } from "next/server";
import { POST as createOrder } from "@/app/api/payments/orders/route";
import { GET } from "@/app/api/payments/orders/[order_no]/route";
import { POST } from "@/app/api/payments/orders/[order_no]/cancel/route";
import { forwardAuthorized } from "@/lib/auth-proxy";

afterEach(() => vi.unstubAllGlobals());
const request = (method: string) => new NextRequest("http://console.test/api/payments/orders", {
  method, headers: { cookie: "una_access=synthetic-token", origin: "http://console.test" },
});
const context = (order_no: string) => ({ params: Promise.resolve({ order_no }) });

describe("payment order number compatibility", () => {
  it.each(["M1234567890123456789", "A20261018120000abcdef0123456789", "W20261018120000abcdef0123456789"])("forwards query and cancel for %s", async (id) => {
    const fetcher = vi.fn().mockImplementation(async () => Response.json({ status: "pending" }));
    vi.stubGlobal("fetch", fetcher);
    expect((await GET(request("GET"), context(id))).status).toBe(200);
    expect((await POST(request("POST"), context(id))).status).toBe(200);
    expect(fetcher).toHaveBeenCalledTimes(2);
    expect(String(fetcher.mock.calls[0][0])).toContain(`/api/v1/payments/orders/${id}`);
    expect(String(fetcher.mock.calls[1][0])).toContain(`/api/v1/payments/orders/${id}/cancel`);
    expect(fetcher.mock.calls.map(([, init]) => init.method)).toEqual(["GET", "POST"]);
  });

  it.each(["M123456789012345678", "M12345678901234567890", "M123456789012345678x", "../wallet", "M1234567890123456789/cancel", "A20261018120000ABCDEF0123456789"])("rejects invalid id %s before upstream", async (id) => {
    const fetcher = vi.fn(); vi.stubGlobal("fetch", fetcher);
    expect((await GET(request("GET"), context(id))).status).toBe(400);
    expect((await POST(request("POST"), context(id))).status).toBe(400);
    expect(fetcher).not.toHaveBeenCalled();
  });

  it("retains method, query, and suffix restrictions at the proxy boundary", async () => {
    const fetcher = vi.fn(); vi.stubGlobal("fetch", fetcher);
    const path = "/api/v1/payments/orders/M1234567890123456789";
    await expect(forwardAuthorized(path, "POST", "token")).rejects.toThrow("allowlisted");
    await expect(forwardAuthorized(path + "?user_id=other", "GET", "token")).rejects.toThrow("allowlisted");
    await expect(forwardAuthorized(path + "/cancel/extra", "POST", "token")).rejects.toThrow("allowlisted");
    expect(fetcher).not.toHaveBeenCalled();
  });

  it("keeps authentication and cancel origin checks", async () => {
    const fetcher = vi.fn(); vi.stubGlobal("fetch", fetcher);
    const ctx = context("M1234567890123456789");
    expect((await GET(new NextRequest("http://console.test/api/payments/orders"), ctx)).status).toBe(401);
    const foreign = new NextRequest("http://console.test/api/payments/orders", { method: "POST", headers: { origin: "http://foreign.test", cookie: "una_access=synthetic" } });
    expect((await POST(foreign, ctx)).status).toBe(403);
    expect(fetcher).not.toHaveBeenCalled();
  });
});


it.each([{ amount: 100 }, { amount: 100, payment_method: "scan" }])("retains deployed unified QR create contract %j", async (body) => {
  const fetcher = vi.fn(async (_url: unknown, init?: RequestInit) => {
    expect(JSON.parse(String(init?.body))).toEqual(body);
    return Response.json({ order_no: "M1234567890123456789", status: "pending" }, { status: 201 });
  });
  vi.stubGlobal("fetch", fetcher);
  const r = await createOrder(new NextRequest("http://console.test/api/payments/orders", { method: "POST", headers: { cookie: "una_access=synthetic", origin: "http://console.test", "content-type": "application/json" }, body: JSON.stringify(body) }));
  expect(r.status).toBe(201);
  expect(r.headers.get("cache-control")).toContain("no-store");
  expect(fetcher).toHaveBeenCalledTimes(1);
});
