import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";

const proxy = vi.hoisted(() => ({ forwardAuthorized: vi.fn(), refresh: vi.fn() }));
vi.mock("next/headers", () => ({ cookies: async () => ({ get: () => ({ value: "synthetic-session" }) }) }));
vi.mock("next/navigation", () => ({ useRouter: () => ({ refresh: proxy.refresh }), redirect: vi.fn() }));
vi.mock("@/components/dashboard-shell", () => ({ DashboardShell: ({ children }: { children: React.ReactNode }) => <>{children}</> }));
vi.mock("@/lib/auth-proxy", () => ({ forwardAuthorized: proxy.forwardAuthorized }));
import BillingPage from "@/app/console/billing/page";

afterEach(() => { cleanup(); vi.unstubAllGlobals(); vi.clearAllMocks(); });
it("keeps deployed recharge/history beside own real usage without creating an order", async () => {
  const at = "2026-10-20T05:00:00Z";
  const data: Record<string, unknown> = {
    "/api/v1/wallet": { wallet: { id: "synthetic-wallet", balance: "2.9923", freeze_balance: "0.0000", promo_balance: "0.0000", version: 1, updated_at: at } },
    "/api/v1/wallet/transactions?limit=5": { transactions: [] },
    "/api/v1/payments/recharge-records?limit=5": { records: [{ source: "recharge", amount: "1.0000", credited_at: at }] },
    "/api/v1/wallet/usage?limit=20": { usage: [{ id: "1234567890abcdef", request_id_display: "1234…cdef", model: "sensenova-6.8-flash-lite", created_at: at, prompt_tokens: 103, completion_tokens: 1352, cached_prompt_tokens: 0, cost: "0.002910", charged_amount: "0.0029", is_billed: true, status: "success" }] },
  };
  proxy.forwardAuthorized.mockImplementation(async (path: string, method: string) => {
    expect(method).toBe("GET"); expect(data).toHaveProperty(path);
    return { response: Response.json(data[path]), payload: data[path] };
  });
  const fetcher = vi.fn(async (url: string, init?: RequestInit) => {
    expect(init?.method ?? "GET").toBe("GET");
    if (url === "/api/recharge-code") return Response.json({ code: null });
    if (url === "/api/recharge-code/records") return Response.json({ records: [] });
    expect(url).toBe("/api/payments/methods");
    return Response.json({ methods: ["scan"] });
  });
  vi.stubGlobal("fetch", fetcher);
  render(await BillingPage());
  expect(screen.getByRole("heading", { name: "账户充值" })).toBeInTheDocument();
  expect(await screen.findByRole("button", { name: "生成付款码" })).toBeEnabled();
  expect(screen.getByText("¥ 2.9923")).toBeInTheDocument();
  expect(screen.getByText("¥ 1.0000")).toBeInTheDocument();
  expect(screen.getByText("sensenova-6.8-flash-lite")).toBeInTheDocument();
  expect(screen.getByText("1352")).toBeInTheDocument();
  expect(screen.getByText("0.0029")).toBeInTheDocument();
  expect(screen.getByText("1234…cdef")).toBeInTheDocument();
  fireEvent.click(screen.getByRole("tab", { name: "收支明细" }));
  expect(screen.getByText("暂无收支记录")).toBeInTheDocument();
  expect(proxy.forwardAuthorized).toHaveBeenCalledTimes(4);
  expect(fetcher).toHaveBeenCalledTimes(3);
  expect(fetcher.mock.calls.map(([url]) => url).sort()).toEqual(["/api/payments/methods", "/api/recharge-code", "/api/recharge-code/records"]);
  expect(screen.getByRole("button", { name: "生成充值码" })).toBeInTheDocument();
});
