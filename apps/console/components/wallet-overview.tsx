"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import { useRouter } from "next/navigation";
import { RechargeForm } from "@/components/recharge-form";
import { rechargeRecordsResponseSchema, walletTransactionsResponseSchema } from "@/lib/schemas";
import type { RechargeRecordsResponse, WalletResponse, WalletTransactionsResponse } from "@/lib/schemas";

export type WalletView = WalletResponse["wallet"];
export type WalletTransactionView = WalletTransactionsResponse["transactions"][number];
export type RechargeRecordView = RechargeRecordsResponse["records"][number];

type RecordsPage = { transactions: WalletTransactionView[]; recharges: RechargeRecordView[]; cursor?: string };
export function WalletOverview({ wallet, transactions, rechargeRecords, transactionAvailable = true, rechargeRecordsAvailable = true, transactionCursor, rechargeCursor, error = "" }: {
  wallet: WalletView | null;
  transactions: WalletTransactionView[];
  rechargeRecords: RechargeRecordView[];
  transactionAvailable?: boolean;
  rechargeRecordsAvailable?: boolean;
  transactionCursor?: string;
  rechargeCursor?: string;
  error?: string;
}) {
  const router = useRouter();
  const refresh = useCallback(() => router.refresh(), [router]);
  const [tab, setTab] = useState<"recharges" | "transactions">("recharges");
  const [pages, setPages] = useState<RecordsPage[]>([]);
  const [loading, setLoading] = useState(false);
  const [pageError, setPageError] = useState("");
  const request = useRef(0);
  useEffect(() => { request.current++; setPages([]); setLoading(false); setPageError(""); }, [tab, transactions, rechargeRecords, transactionCursor, rechargeCursor]);
  useEffect(() => () => { request.current++; }, []);
  const current = pages.at(-1) ?? { transactions, recharges: rechargeRecords, cursor: tab === "recharges" ? rechargeCursor : transactionCursor };
  const available = tab === "recharges" ? rechargeRecordsAvailable : transactionAvailable;
  async function nextPage() {
    if (!current.cursor || loading) return;
    const sequence = ++request.current;
    setLoading(true); setPageError("");
    try {
      const path = tab === "recharges" ? "payments/recharge-records" : "wallet/transactions";
      const response = await fetch(`/api/${path}?${new URLSearchParams({ limit: "5", cursor: current.cursor })}`, { cache: "no-store" });
      if (sequence !== request.current) return;
      if (response.status === 401) { window.location.assign("/api/auth/session?return=/console/billing"); return; }
      if (!response.ok) throw new Error();
      const payload = await response.json();
      const data = tab === "recharges" ? rechargeRecordsResponseSchema.parse(payload) : walletTransactionsResponseSchema.parse(payload);
      if (sequence !== request.current) return;
      setPages(previous => [...previous, { transactions: "transactions" in data ? data.transactions : [], recharges: "records" in data ? data.records : [], cursor: data.next_cursor }]);
    } catch { if (sequence === request.current) setPageError("记录加载失败，请重试。"); }
    finally { if (sequence === request.current) setLoading(false); }
  }
  return <>
    <div className="billing-heading"><h1>账单与充值</h1></div>
    {error && <p className="form-error billing-error" role="alert">{error}<button type="button" onClick={refresh}>刷新</button></p>}
    <section className="billing-balances" aria-label="钱包余额总览">
      <article><span>账户余额</span><strong>{moneyDisplay(wallet?.balance)}</strong></article>
      <article><span>返利金</span><strong>{moneyDisplay(wallet?.promo_balance)}</strong></article>
      <article><span>冻结金额</span><strong>{moneyDisplay(wallet?.freeze_balance)}</strong></article>
    </section>
    <RechargeForm onCredited={refresh} accountStorageKey={wallet?.id} />
    <section className="panel billing-records" aria-label="账单记录">
      <div className="billing-record-tabs" role="tablist" aria-label="记录类型">{(["recharges", "transactions"] as const).map(value => <button key={value} type="button" role="tab" id={`tab-${value}`} aria-controls="billing-record-panel" aria-selected={tab === value} tabIndex={tab === value ? 0 : -1} onClick={() => setTab(value)} onKeyDown={event => {
        if (["ArrowLeft", "ArrowRight", "Home", "End"].includes(event.key)) {
          event.preventDefault();
          const next = event.key === "Home" ? "recharges" : event.key === "End" ? "transactions" : value === "recharges" ? "transactions" : "recharges";
          setTab(next); document.getElementById(`tab-${next}`)?.focus();
        }
      }}>{value === "recharges" ? "充值记录" : "收支明细"}</button>)}</div>
      <div id="billing-record-panel" role="tabpanel" aria-labelledby={`tab-${tab}`} aria-busy={loading}>
        {!available ? <div className="billing-empty"><b>{tab === "recharges" ? "充值记录暂不可用" : "收支明细暂不可用"}</b><button type="button" onClick={refresh}>刷新重试</button></div>
          : tab === "recharges" ? <RechargePanel rows={current.recharges} /> : <WalletLedgerPanel rows={current.transactions} />}
        {pageError && <p className="form-error" role="alert">{pageError}</p>}
        {available && (pages.length > 0 || current.cursor) && <div className="billing-pagination"><button type="button" disabled={!pages.length || loading} onClick={() => { request.current++; setPages(previous => previous.slice(0, -1)); setPageError(""); }}>上一页</button><span>第 {pages.length + 1} 页</span><button type="button" disabled={!current.cursor || loading} onClick={nextPage}>{loading ? "加载中…" : "下一页"}</button></div>}
      </div>
    </section>
  </>;
}

function WalletLedgerPanel({ rows }: { rows: WalletTransactionView[] }) {
  return rows.length === 0 ? <div className="billing-empty">暂无收支记录</div> : <div className="billing-table-wrap" role="region" aria-label="收支明细，可横向滚动" tabIndex={0}><table><caption className="sr-only">收支明细</caption><thead><tr><th>类型</th><th>变动金额（元）</th><th>账户余额（元）</th><th>时间</th></tr></thead><tbody>{rows.map(item => <tr key={item.id}><td><span className="ledger-type">{walletTypeLabel(item.type)}</span><details><summary>详情</summary><dl><dt>流水号</dt><dd><code>{item.transaction_no}</code></dd><dt>资金类型</dt><dd>{scopeLabel(item.balance_scope)}</dd><dt>返利金余额</dt><dd>¥ {item.promo_balance_after}</dd><dt>冻结金额</dt><dd>¥ {item.freeze_balance_after}</dd></dl></details></td><td className={item.amount.startsWith("-") ? "negative" : "positive"}>{item.amount.startsWith("-") ? "" : "+"}{item.amount}</td><td>{item.balance_after}</td><td>{formatDateTime(item.created_at)}</td></tr>)}</tbody></table></div>;
}
function RechargePanel({ rows }: { rows: RechargeRecordView[] }) {
  return rows.length === 0 ? <div className="billing-empty">暂无到账记录</div> : <div className="billing-table-wrap" role="region" aria-label="充值记录" tabIndex={0}><table className="billing-recharge-table"><caption className="sr-only">充值记录</caption><thead><tr><th>到账时间</th><th>充值类型</th><th>充值金额（元）</th></tr></thead><tbody>{rows.map((item, index) => <tr key={`${item.credited_at}-${item.amount}-${index}`}><td>{formatDateTime(item.credited_at)}</td><td>{item.source === "recharge_code" ? "充值码代充" : "普通充值"}</td><td>¥ {item.amount}</td></tr>)}</tbody></table></div>;
}

function moneyDisplay(value?: string | null) { return value ? `¥ ${value}` : "—"; }
function walletTypeLabel(type: string) { return ({ recharge: "充值", consume: "API 消费", freeze: "预冻结", unfreeze: "解冻", freeze_refund: "冻结退回", refund: "退款", adjust: "调整 / 冲正", promo_credit: "返利入账", promo_convert: "历史转换", rebate_reverse: "返利冲正", outflow: "资金转出" } as Record<string, string>)[type] ?? "其他钱包变动"; }
function scopeLabel(scope: WalletTransactionView["balance_scope"]) { return ({ available: "金额", frozen: "冻结金额", transfer: "资金转移" } as const)[scope]; }
function formatDateTime(value: string) { const date = new Date(value); return Number.isNaN(date.getTime()) ? "—" : new Intl.DateTimeFormat("zh-CN", { timeZone: "Asia/Shanghai", year: "numeric", month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", hour12: false }).format(date); }
