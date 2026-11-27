import { DashboardShell } from "@/components/dashboard-shell";

export default function BillingLoading() {
  return <DashboardShell active="billing"><div className="dashboard__content billing-content"><div className="billing-heading"><div><span className="eyebrow">BILLING</span><h1>账单与余额</h1><p role="status" aria-live="polite">正在加载钱包、流水与充值到账记录…</p></div></div><section className="wallet-cards wallet-cards--balances" aria-hidden="true"><article className="wallet-primary"><span>金额</span><strong>—</strong></article><article><span>返利金</span><strong>—</strong></article><article><span>冻结金额</span><strong>—</strong></article></section></div></DashboardShell>;
}
