import { readFileSync } from "node:fs";
import { join } from "node:path";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, vi, describe, expect, it } from "vitest";
import { WalletOverview } from "@/components/wallet-overview";

vi.mock("next/navigation", () => ({ useRouter: () => ({ refresh: vi.fn() }) }));

describe("Batch 4 console read UI", () => {
  beforeEach(() => vi.stubGlobal("fetch", vi.fn().mockResolvedValue({ ok: true, json: async () => ({ methods: [] }) })));
  afterEach(() => { cleanup(); vi.unstubAllGlobals(); });

  it("keeps unavailable partial reads distinct from empty histories", () => {
    render(<WalletOverview wallet={null} transactions={[]} rechargeRecords={[]} transactionAvailable={false} rechargeRecordsAvailable={false} error="钱包余额暂时不可用" />);
    expect(screen.getByRole("alert")).toHaveTextContent("钱包余额暂时不可用");
    expect(screen.getAllByText("—")).toHaveLength(3);
    expect(screen.getByText("充值记录暂不可用")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("tab", { name: "收支明细" }));
    expect(screen.getByText("收支明细暂不可用")).toBeInTheDocument();
    expect(screen.queryByText("暂无到账记录")).not.toBeInTheDocument();
  });

  it("uses only the frozen Batch 4 read paths in billing and referral pages", () => {
    const billing = source("app/console/billing/page.tsx");
    const referral = source("app/console/referral/page.tsx");
    expect(billing).toContain("/api/v1/payments/recharge-records?limit=5");
    expect(referral).toContain("/api/v1/referral/daily-settlements?limit=50");
    for (const retired of ["/api/v1/referral/ledger/promo", "/api/v1/referral/releases", "/api/v1/agent/withdrawals", "ReferralWithdrawalForm"]) {
      expect(`${billing}\n${referral}`).not.toContain(retired);
    }
  });

  it("states the active funds order and referral eligibility without promising withdrawal", () => {
    const wallet = source("components/wallet-overview.tsx");
    const referral = source("app/console/referral/page.tsx");
    expect(wallet).not.toContain("活动赠金 → 充值 → 返利金");
    expect(`${wallet}\n${referral}`).toContain("仅充值资金消费产生返利");
    expect(referral).not.toContain("可提现佣金");
    expect(referral).not.toContain("提现记录");
  });
});

function source(relativePath: string) {
  return readFileSync(join(process.cwd(), relativePath), "utf8");
}
