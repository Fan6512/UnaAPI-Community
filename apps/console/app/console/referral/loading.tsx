import { DashboardShell } from "@/components/dashboard-shell";

export default function ReferralLoading() {
  return <DashboardShell active="referral"><div className="dashboard__content referral-content"><div className="welcome-row"><div><span className="eyebrow">REFERRAL · 灰度内测</span><h1>邀请与返利</h1><p role="status" aria-live="polite">正在加载邀请概览与每日返利结算…</p></div></div><section className="metric-grid referral-metrics" aria-hidden="true"><article><span>返利金</span><strong>—</strong></article><article><span>邀请用户</span><strong>—</strong></article><article><span>当前返利比例</span><strong>—</strong></article></section></div></DashboardShell>;
}
