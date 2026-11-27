import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { DashboardShell } from "@/components/dashboard-shell";
import { RegisterForm } from "@/components/register-form";
import { WalletOverview } from "@/components/wallet-overview";

const navigation = vi.hoisted(() => ({ ref: "", replace: vi.fn(), refresh: vi.fn() }));

vi.mock("next/navigation", () => ({
  useRouter: () => ({ replace: navigation.replace, refresh: navigation.refresh }),
  useSearchParams: () => new URLSearchParams(navigation.ref ? { ref: navigation.ref } : {}),
}));

describe("Batch 1 console customer paths", () => {
  beforeEach(() => {
    navigation.ref = "";
    navigation.replace.mockReset();
    navigation.refresh.mockReset();
    delete process.env.NEXT_PUBLIC_EMAIL_VERIFICATION_REQUIRED;
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue({ ok: true, json: async () => ({ user: {} }) }));
  });

  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it.each([
    ["no referral", "", undefined, undefined],
    ["URL referral", "ABCDEF0123456789", undefined, "abcdef0123456789"],
    ["manual override", "abcdef0123456789", "1234567890abcdef", "1234567890abcdef"],
    ["clear URL referral", "abcdef0123456789", "", undefined],
  ])("submits registration with %s", async (_name, initialRef, manualValue, expectedCode) => {
    navigation.ref = initialRef;
    const user = userEvent.setup();
    render(<RegisterForm />);
    await user.type(screen.getByLabelText("邮箱地址"), "person@example.com");
    await user.type(screen.getByLabelText("设置密码"), "password1");
    await user.type(screen.getByLabelText("确认密码"), "password1");
    await user.click(screen.getByRole("checkbox"));
    const referralInput = screen.getByRole("textbox", { name: /邀请码/ });
    if (manualValue !== undefined) {
      await user.clear(referralInput);
      if (manualValue) await user.type(referralInput, manualValue);
    }
    fireEvent.submit(screen.getByRole("button", { name: /创建账号/ }).closest("form")!);
    await waitFor(() => expect(fetch).toHaveBeenCalledTimes(1));
    const request = vi.mocked(fetch).mock.calls[0]?.[1] as RequestInit;
    const body = JSON.parse(String(request.body)) as { referral_code?: string };
    expect(body.referral_code).toBe(expectedCode);
  });

  it("keeps an invalid referral code editable and blocks submission", async () => {
    navigation.ref = "not-valid";
    const user = userEvent.setup();
    render(<RegisterForm />);
    await user.type(screen.getByLabelText("邮箱地址"), "person@example.com");
    await user.type(screen.getByLabelText("设置密码"), "password1");
    await user.type(screen.getByLabelText("确认密码"), "password1");
    await user.click(screen.getByRole("checkbox"));
    fireEvent.submit(screen.getByRole("button", { name: /创建账号/ }).closest("form")!);
    expect(await screen.findByRole("alert")).toHaveTextContent("邀请码应为 16–32 位字母或数字");
    expect(fetch).not.toHaveBeenCalled();
  });

  it("keeps billing, referral and account reachable from the five-item mobile navigation", () => {
    render(<DashboardShell active="referral"><p>content</p></DashboardShell>);
    const mobile = screen.getByRole("navigation", { name: "控制台移动导航" });
    expect(within(mobile).getByRole("link", { name: "账单" })).toHaveAttribute("href", "/console/billing");
    fireEvent.click(within(mobile).getByText("更多"));
    expect(within(mobile).getByRole("link", { name: "邀请返利" })).toHaveAttribute("href", "/console/referral");
    expect(within(mobile).getByRole("link", { name: "账户设置" })).toHaveAttribute("href", "/console/account");
  });

  it("renders the three wallet balances and separates credited recharges from wallet entries", () => {
    render(<WalletOverview wallet={{ id: "w", balance: "12.3456", freeze_balance: "1.0000", promo_balance: "3.2100", version: 2, updated_at: "2026-08-30T00:00:00Z" }} transactions={[]} rechargeRecords={[{ source: "recharge" as const, credited_at: "2026-08-30T00:00:00Z", amount: "20.0000" }]} />);
    expect(screen.getByText("账户余额")).toBeInTheDocument();
    expect(screen.getByText("冻结金额")).toBeInTheDocument();
    expect(screen.getByText("返利金")).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "收支明细" })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "充值记录" })).toHaveAttribute("aria-selected", "true");
    expect(screen.getByText("¥ 20.0000")).toBeInTheDocument();
    expect(screen.queryByText(/钱包账本版本|商户审核|只读事实/)).not.toBeInTheDocument();
  });

  it("renders equal-time equal-amount recharge rows without duplicate React keys", () => {
    const error = vi.spyOn(console, "error").mockImplementation(() => undefined);
    const recharge = { source: "recharge" as const, credited_at: "2026-08-30T00:00:00Z", amount: "20.0000" };
    render(<WalletOverview wallet={null} transactions={[]} rechargeRecords={[recharge, recharge]} />);
    expect(screen.getAllByText("¥ 20.0000")).toHaveLength(2);
    expect(error.mock.calls.flat().join(" ")).not.toContain("same key");
    error.mockRestore();
  });
});
