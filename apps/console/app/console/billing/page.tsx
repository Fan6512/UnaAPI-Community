import { RechargeCodePanel } from "@/components/recharge-code-panel";
import { WalletUsage } from "@/components/wallet-usage";
import { cookies } from "next/headers";
import { redirect } from "next/navigation";
import { DashboardShell } from "@/components/dashboard-shell";
import { WalletOverview, type RechargeRecordView, type WalletTransactionView, type WalletView } from "@/components/wallet-overview";
import { forwardAuthorized } from "@/lib/auth-proxy";
import { rechargeRecordsResponseSchema, walletResponseSchema, walletTransactionsResponseSchema, walletUsageResponseSchema, type WalletUsageResponse } from "@/lib/schemas";

export default async function BillingPage() {
  const accessToken = (await cookies()).get("una_access")?.value;
  if (!accessToken) redirect("/api/auth/session?return=/console/billing");
  let wallet: WalletView | null = null;
  let transactions: WalletTransactionView[] = [];
  let rechargeRecords: RechargeRecordView[] = [];
  let usage: WalletUsageResponse = { usage: [] };
  let usageAvailable = false;
  let transactionCursor: string | undefined;
  let rechargeCursor: string | undefined;
  let transactionAvailable = true;
  let rechargeRecordsAvailable = true;
  const errors: string[] = [];
  try {
    const [walletResult, transactionResult, rechargeResult, usageResult] = await Promise.all([
      forwardAuthorized("/api/v1/wallet", "GET", accessToken),
      forwardAuthorized("/api/v1/wallet/transactions?limit=5", "GET", accessToken),
      forwardAuthorized("/api/v1/payments/recharge-records?limit=5", "GET", accessToken),
      forwardAuthorized("/api/v1/wallet/usage?limit=20", "GET", accessToken),
    ]);
    const results = [walletResult, transactionResult, rechargeResult, usageResult];
    if (results.some(({ response }) => response.status === 401)) redirect("/api/auth/session?return=/console/billing");
    if (usageResult.response.ok) {
      const parsed = walletUsageResponseSchema.safeParse(usageResult.payload);
      if (parsed.success) { usage = parsed.data; usageAvailable = true; }
    }
    if (walletResult.response.ok) {
      const parsed = walletResponseSchema.safeParse(walletResult.payload);
      if (parsed.success) wallet = parsed.data.wallet; else errors.push("钱包余额返回格式异常");
    } else errors.push(messageOf(walletResult.payload, "钱包余额暂时不可用"));
    if (transactionResult.response.ok) {
      const parsed = walletTransactionsResponseSchema.safeParse(transactionResult.payload);
      if (parsed.success) { transactions = parsed.data.transactions; transactionCursor = parsed.data.next_cursor; } else { transactionAvailable = false; errors.push("钱包流水返回格式异常"); }
    } else { transactionAvailable = false; errors.push(messageOf(transactionResult.payload, "钱包流水暂时不可用")); }
    if (rechargeResult.response.ok) {
      const parsed = rechargeRecordsResponseSchema.safeParse(rechargeResult.payload);
      if (parsed.success) { rechargeRecords = parsed.data.records; rechargeCursor = parsed.data.next_cursor; } else { rechargeRecordsAvailable = false; errors.push("充值记录返回格式异常"); }
    } else { rechargeRecordsAvailable = false; errors.push(messageOf(rechargeResult.payload, "充值记录暂时不可用")); }
  } catch (reason) {
    if (reason && typeof reason === "object" && "digest" in reason) throw reason;
    transactionAvailable = false;
    rechargeRecordsAvailable = false;
    errors.push("账单服务暂时不可用");
  }
  return <DashboardShell active="billing"><div className="dashboard__content billing-content"><WalletOverview wallet={wallet} transactions={transactions} rechargeRecords={rechargeRecords} transactionAvailable={transactionAvailable} rechargeRecordsAvailable={rechargeRecordsAvailable} transactionCursor={transactionCursor} rechargeCursor={rechargeCursor} error={[...new Set(errors)].join("；")} /><RechargeCodePanel /><WalletUsage initialPage={usage} available={usageAvailable} /></div></DashboardShell>;
}

function messageOf(payload: unknown, fallback: string) { return payload && typeof payload === "object" && typeof (payload as { message?: unknown }).message === "string" ? (payload as { message: string }).message : fallback; }
