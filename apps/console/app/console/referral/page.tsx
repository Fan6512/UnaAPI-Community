import { cookies } from "next/headers";
import { redirect } from "next/navigation";
import { DashboardShell } from "@/components/dashboard-shell";
import { forwardAuthorized } from "@/lib/auth-proxy";
import { dailySettlementsResponseSchema, referralOverviewResponseSchema, walletResponseSchema, type DailySettlementsResponse, type ReferralOverviewResponse, type WalletResponse } from "@/lib/schemas";

export default async function ReferralPage() {
  const token = (await cookies()).get("una_access")?.value;
  if (!token) redirect("/api/auth/session?return=/console/referral");
  let wallet: WalletResponse["wallet"] | null = null;
  let overview: ReferralOverviewResponse | null = null;
  let settlements: DailySettlementsResponse["settlements"] | null = null;
  const errors: string[] = [];
  try {
    const [walletResult, overviewResult, settlementsResult] = await Promise.all([
      forwardAuthorized("/api/v1/wallet", "GET", token),
      forwardAuthorized("/api/v1/referral/me", "GET", token),
      forwardAuthorized("/api/v1/referral/daily-settlements?limit=50", "GET", token),
    ]);
    if ([walletResult, overviewResult, settlementsResult].some(({ response }) => response.status === 401)) redirect("/api/auth/session?return=/console/referral");
    if (walletResult.response.ok) {
      const parsed = walletResponseSchema.safeParse(walletResult.payload);
      if (parsed.success) wallet = parsed.data.wallet; else errors.push("返利金余额返回格式异常");
    } else errors.push(messageOf(walletResult.payload, "返利金余额暂时不可用"));
    if (overviewResult.response.ok) {
      const parsed = referralOverviewResponseSchema.safeParse(overviewResult.payload);
      if (parsed.success) overview = parsed.data; else errors.push("邀请概览返回格式异常");
    } else errors.push(messageOf(overviewResult.payload, "邀请概览暂时不可用"));
    if (settlementsResult.response.ok) {
      const parsed = dailySettlementsResponseSchema.safeParse(settlementsResult.payload);
      if (parsed.success) settlements = parsed.data.settlements; else errors.push("每日返利记录返回格式异常");
    } else errors.push(messageOf(settlementsResult.payload, "每日返利记录暂时不可用"));
  } catch (reason) {
    if (reason && typeof reason === "object" && "digest" in reason) throw reason;
    errors.push("邀请返利服务暂时不可用");
  }

  const code = overview?.profile.referral_code || "";
  const inviteLink = code ? `/register?ref=${encodeURIComponent(code)}` : "";
  const isAgent = overview?.profile.role === "agent";
  const currentRate = overview?.current_rule ? (isAgent ? overview.current_rule.agent_rebate_rate_bps : overview.current_rule.user_rebate_rate_bps) : undefined;

  return <DashboardShell active="referral"><div className="dashboard__content referral-content">
    <div className="welcome-row"><div><span className="eyebrow">REFERRAL · 灰度内测</span><h1>邀请与返利</h1><p>仅充值资金消费产生返利；返利按业务日结算后直接进入返利金。</p></div>{overview?.profile.role === "agent" && <span className="referral-identity">代理 · {agentStatusLabel(overview.profile.agent_status)}</span>}</div>
    {errors.length > 0 && <p className="form-error" role="alert">部分邀请返利数据加载失败：{[...new Set(errors)].join("；")}。可刷新页面重试。</p>}
    <section className="metric-grid referral-metrics" aria-label="邀请返利概览">
      <article><span>返利金</span><strong>{moneyDisplay(wallet?.promo_balance)}</strong><small>可直接用于 API 消费，不转换为普通金额</small></article>
      <article><span>邀请用户</span><strong>{overview ? overview.invite_count : "—"}</strong><small>一层邀请关系</small></article>
      <article><span>当前返利比例</span><strong>{formatRate(currentRate)}</strong><small>仅以充值资金消费为结算基数</small></article>
    </section>
    <section className="dashboard-grid referral-overview-grid">
      <article className="panel"><div className="panel__heading"><div><span>我的邀请链接</span><small>INVITE LINK</small></div></div><div className="referral-code"><code>{code || "暂未生成"}</code><span>{inviteLink || "暂不可用"}</span></div><p className="muted">邀请关系只建立一次；活动赠金和返利金消费不产生新返利。详见<a href="/legal/referral/referral-program-rules.html" target="_blank" rel="noopener">返利计划规则</a>{isAgent && <>与<a href="/legal/referral/agent-promotion-agreement.html" target="_blank" rel="noopener">代理推广协议</a></>}。</p></article>
      <article className="panel"><div className="panel__heading"><div><span>现行口径</span><small>ACTIVE RULE</small></div></div><dl className="referral-rule-list"><div><dt>资金顺序</dt><dd>活动赠金 → 充值 → 返利金</dd></div><div><dt>返利来源</dt><dd>仅充值资金消费</dd></div><div><dt>入账位置</dt><dd>返利金</dd></div></dl></article>
    </section>
    <DailySettlementPanel settlements={settlements} />
  </div></DashboardShell>;
}

function DailySettlementPanel({ settlements }: { settlements: DailySettlementsResponse["settlements"] | null }) {
  return <section className="panel referral-settlement-panel"><div className="panel__heading"><div><span>每日返利结算</span><small>DAILY SETTLEMENTS</small></div><small>时间：Asia/Shanghai</small></div>
    {settlements === null ? <div className="billing-empty"><b>每日返利记录暂不可用</b><p>该状态不代表没有返利，请刷新页面重试。</p></div> : settlements.length === 0 ? <div className="billing-empty"><b>暂无每日返利记录</b><p>仅充值资金消费产生返利；符合条件后按业务日生成。</p></div> : <div className="table-wrap" role="region" aria-label="每日返利结算，可横向滚动" tabIndex={0}><table><caption className="sr-only">每日返利结算</caption><thead><tr><th>业务日</th><th>结算基数</th><th>比例</th><th>应结返利</th><th>已入账</th><th>状态</th><th>更新时间</th></tr></thead><tbody>{settlements.map((item) => <tr key={item.id}><td>{item.business_date}</td><td>¥ {item.basis_amount}</td><td>{formatRate(item.rate_bps)}</td><td>¥ {item.target_amount}</td><td>¥ {item.applied_amount}</td><td><span className="settlement-status">{settlementStatusLabel(item.status)}</span>{item.status === "manual_review" && <small className="settlement-note">需人工确认，不代表结算失败</small>}</td><td>{formatDateTime(item.updated_at)}</td></tr>)}</tbody></table></div>}
  </section>;
}

function moneyDisplay(value?: string | null) { return value ? `¥ ${value}` : "—"; }
function formatRate(value?: number) { return typeof value === "number" ? `${(value / 100).toFixed(2)}%` : "—"; }
function agentStatusLabel(value: ReferralOverviewResponse["profile"]["agent_status"]) { return ({ none: "未启用", active: "正常", paused: "已暂停", revoked: "已撤销" } as const)[value]; }
function settlementStatusLabel(value: DailySettlementsResponse["settlements"][number]["status"]) { return ({ pending: "待处理", applying: "处理中", settled: "已结算", retryable_failed: "等待重试", manual_review: "人工复核" } as const)[value]; }
function formatDateTime(value: string) { const date = new Date(value); return Number.isNaN(date.getTime()) ? "—" : new Intl.DateTimeFormat("zh-CN", { timeZone: "Asia/Shanghai", year: "numeric", month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", hour12: false }).format(date); }
function messageOf(payload: unknown, fallback: string) { return payload && typeof payload === "object" && typeof (payload as { message?: unknown }).message === "string" ? (payload as { message: string }).message : fallback; }
