import { WalletUsage } from "@/components/wallet-usage";
import { cookies } from "next/headers";
import { redirect } from "next/navigation";
import { ArrowRight, Boxes, Play, Plus } from "lucide-react";
import { DashboardShell } from "@/components/dashboard-shell";
import { forwardAuthorized, forwardMe, readUser, type AuthUser } from "@/lib/auth-proxy";
import { walletResponseSchema, walletUsageResponseSchema, type WalletUsageResponse, type WalletResponse } from "@/lib/schemas";

export default async function ConsolePage() {
  const store = await cookies();
  const accessToken = store.get("una_access")?.value;
  if (!accessToken) redirect("/api/auth/session?return=/console");
  let user: AuthUser | null = null;
  let keyCount: number | null = null;
  let wallet: WalletResponse["wallet"] | null = null;
  let usage: WalletUsageResponse = { usage: [] };
  let usageAvailable = false;
  const errors: string[] = [];
  try {
    const { response, payload } = await forwardMe(accessToken);
    if (response.status === 401) redirect("/api/auth/session?return=/console");
    if (response.status === 403) return <UnavailableConsole message={messageOf(payload, "账户当前无权访问控制台")} />;
    if (!response.ok) throw new Error("Business API unavailable");
    user = readUser(payload);
    const [keys, walletResult, usageResult] = await Promise.all([
      forwardAuthorized("/api/v1/api-keys", "GET", accessToken),
      forwardAuthorized("/api/v1/wallet", "GET", accessToken),
      forwardAuthorized("/api/v1/wallet/usage?limit=20", "GET", accessToken),
    ]);
    if ([keys, walletResult, usageResult].some(({ response }) => response.status === 401)) redirect("/api/auth/session?return=/console");
    if (usageResult.response.ok) {
      const parsed = walletUsageResponseSchema.safeParse(usageResult.payload);
      if (parsed.success) { usage = parsed.data; usageAvailable = true; }
    }
    if (keys.response.ok && keys.payload && typeof keys.payload === "object") {
      const list = (keys.payload as { api_keys?: unknown }).api_keys;
      if (Array.isArray(list)) keyCount = list.filter((item) => item && typeof item === "object" && (item as { status?: string }).status === "active").length;
    }
    if (walletResult.response.ok) {
      const parsed = walletResponseSchema.safeParse(walletResult.payload);
      if (parsed.success) wallet = parsed.data.wallet;
    }
    if (keys.response.status === 403) errors.push(messageOf(keys.payload, "API 密钥当前不可用"));
    if (walletResult.response.status === 403) errors.push(messageOf(walletResult.payload, "钱包当前不可用"));
  } catch (error) {
    if (error && typeof error === "object" && "digest" in error) throw error;
    throw new Error("认证服务暂时不可用，请稍后重试。");
  }
  if (!user) redirect("/api/auth/session?return=/console");
  return <DashboardShell active="overview"><div className="dashboard__content">
    <div className="welcome-row"><div><span className="eyebrow">OVERVIEW</span><h1>欢迎回来。</h1><p>{user.email} · 这里是你的 UnaAPI 工作台。</p></div><a className="button button--dark compact" href="/console/keys">创建 API Key <Plus size={14} strokeWidth={2.2} aria-hidden /></a></div>
    <section className="metric-grid">
      <article><span>金额</span><strong>{wallet === null ? "—" : `¥ ${wallet.balance}`}</strong><small>{wallet === null ? "钱包服务暂不可读" : `冻结金额 ¥ ${wallet.freeze_balance}`}</small></article>
      <article><span>返利金</span><strong>{wallet === null ? "—" : `¥ ${wallet.promo_balance}`}</strong><small>{wallet === null ? "返利金暂不可读" : "可直接用于 API 消费"}</small></article>
      <article><span>API 密钥</span><strong>{keyCount ?? "—"}</strong><small>{keyCount === null ? "密钥服务暂不可读" : String(keyCount) + " 个活跃密钥"}</small></article>
      <article><span>今日可用性</span><strong>—</strong><small>模型请求与消费明细见下方</small></article>
    </section>
    {errors.length > 0 && <p className="form-error" role="alert">部分控制台数据不可用：{[...new Set(errors)].join("；")}。</p>}
    <section className="dashboard-grid">
      <WalletUsage initialPage={usage} available={usageAvailable} />
      <article className="panel quick-panel"><div className="panel__heading"><div><span>快速开始</span><small>QUICK START</small></div></div><ol><li className="done"><b>1</b><div><strong>创建账号</strong><span>已完成</span></div></li><li><b>2</b><div><strong>账户充值</strong><span>使用微信或支付宝扫码充值</span></div><a href="/console/billing">查看余额 <ArrowRight aria-hidden="true" /></a></li><li><b>3</b><div><strong>创建 API Key</strong><span>密钥仅在创建时展示一次</span></div><a href="/console/keys">创建 <ArrowRight aria-hidden="true" /></a></li></ol></article>
    </section>
    <section className="panel models-panel"><div className="panel__heading"><div><span>模型与调试</span><small>MODELS & PLAYGROUND</small></div></div><div className="console-entry-grid"><article><span><Boxes size={17} strokeWidth={1.9} aria-hidden /></span><div><strong>模型广场</strong><p>查看当前已启用的公共模型别名与能力。</p><a href="/console/models">浏览目录 <ArrowRight aria-hidden="true" /></a></div></article><article><span><Play size={17} strokeWidth={1.9} aria-hidden /></span><div><strong>Playground</strong><p>使用自己的 API Key 发起非流式文本测试。</p><a href="/console/playground">开始调试 <ArrowRight aria-hidden="true" /></a></div></article></div></section>
  </div></DashboardShell>;
}

function UnavailableConsole({ message }: { message: string }) {
  return <DashboardShell active="overview"><div className="dashboard__content"><div className="welcome-row"><div><span className="eyebrow">OVERVIEW</span><h1>控制台暂不可用</h1><p role="alert">{message}</p></div></div></div></DashboardShell>;
}

function messageOf(payload: unknown, fallback: string) { return payload && typeof payload === "object" && typeof (payload as { message?: unknown }).message === "string" ? (payload as { message: string }).message : fallback; }
