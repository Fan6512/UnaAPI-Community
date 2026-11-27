import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const mocks = vi.hoisted(() => ({
  redirect: vi.fn((path: string) => { throw Object.assign(new Error(`REDIRECT:${path}`), { digest: "NEXT_REDIRECT" }); }),
  forwardMe: vi.fn(),
  forwardAuthorized: vi.fn(),
}));

vi.mock("next/headers", () => ({ cookies: async () => ({ get: () => ({ value: "access-token" }) }) }));
vi.mock("next/navigation", () => ({ redirect: mocks.redirect, useRouter: () => ({ refresh: vi.fn() }) }));
vi.mock("@/components/dashboard-shell", () => ({ DashboardShell: ({ children }: { children: React.ReactNode }) => <>{children}</> }));
vi.mock("@/lib/auth-proxy", () => ({
  forwardMe: mocks.forwardMe,
  forwardAuthorized: mocks.forwardAuthorized,
  readUser: (payload: unknown) => (payload as { user: unknown }).user,
}));

import ConsolePage from "@/app/console/page";
import BillingPage from "@/app/console/billing/page";
import ReferralPage from "@/app/console/referral/page";

const result = (status: number, payload: unknown) => ({ response: new Response(JSON.stringify(payload), { status }), payload });
const wallet = { wallet: { id: "wallet-1", balance: "1.0000", freeze_balance: "0.0000", promo_balance: "0.0000", version: 1, updated_at: "2026-09-21T01:02:03Z" } };

describe("Batch 4 page status handling", () => {
  beforeEach(() => {
    mocks.redirect.mockClear();
    mocks.forwardMe.mockReset();
    mocks.forwardAuthorized.mockReset();
  });
  afterEach(cleanup);

  it.each([
    ["overview", async () => { mocks.forwardMe.mockResolvedValue(result(401, { message: "invalid" })); await ConsolePage(); }],
    ["billing", async () => { mocks.forwardAuthorized.mockResolvedValue(result(401, { message: "invalid" })); await BillingPage(); }],
    ["referral", async () => { mocks.forwardAuthorized.mockResolvedValue(result(401, { message: "invalid" })); await ReferralPage(); }],
  ])("sends %s 401 responses to session recovery", async (_name, invoke) => {
    await expect(invoke()).rejects.toThrow("REDIRECT:/api/auth/session");
    expect(mocks.redirect).toHaveBeenCalledTimes(1);
  });

  it("renders auth/me 403 as unavailable without session recovery", async () => {
    mocks.forwardMe.mockResolvedValue(result(403, { message: "账户已停用" }));
    render(await ConsolePage());
    expect(screen.getByRole("alert")).toHaveTextContent("账户已停用");
    expect(mocks.redirect).not.toHaveBeenCalled();
  });

  it("keeps overview business-read 403 on the page without a recovery loop", async () => {
    mocks.forwardMe.mockResolvedValue(result(200, { user: { email: "user@example.test" } }));
    mocks.forwardAuthorized
      .mockResolvedValueOnce(result(403, { message: "密钥无权访问" }))
      .mockResolvedValueOnce(result(200, wallet))
      .mockResolvedValueOnce(result(200, { usage: [] }));
    render(await ConsolePage());
    expect(screen.getByRole("alert")).toHaveTextContent("密钥无权访问");
    expect(mocks.redirect).not.toHaveBeenCalled();
  });

  it("renders billing 403 as partial unavailable data without session recovery", async () => {
    mocks.forwardAuthorized.mockResolvedValue(result(403, { message: "账单无权访问" }));
    render(await BillingPage());
    expect(screen.getAllByRole("alert").some((alert) => alert.textContent?.includes("账单无权访问"))).toBe(true);
    expect(screen.getByText("用量暂不可读，请稍后刷新；不代表没有消费。")).toBeInTheDocument();
    expect(mocks.redirect).not.toHaveBeenCalled();
  });

  it("renders referral 403 as partial unavailable data without session recovery", async () => {
    mocks.forwardAuthorized.mockResolvedValue(result(403, { message: "返利无权访问" }));
    render(await ReferralPage());
    expect(screen.getByRole("alert")).toHaveTextContent("返利无权访问");
    expect(mocks.redirect).not.toHaveBeenCalled();
  });
});
