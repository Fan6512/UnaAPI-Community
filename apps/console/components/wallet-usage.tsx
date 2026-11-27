"use client";

import { useEffect, useState } from "react";
import { walletUsageResponseSchema, type WalletUsageResponse } from "@/lib/schemas";

export function WalletUsage({ initialPage, available = true }: { initialPage: WalletUsageResponse; available?: boolean }) {
  const [page, setPage] = useState(initialPage);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => { setPage(initialPage); setError(""); }, [initialPage]);
  async function more() {
    if (!page.next_cursor || pending) return;
    setPending(true); setError("");
    try {
      const response = await fetch(`/api/wallet/usage?limit=20&cursor=${encodeURIComponent(page.next_cursor)}`, { cache: "no-store", credentials: "same-origin" });
      if (!response.ok) throw new Error("用量加载失败，请重新登录或稍后重试");
      const next = walletUsageResponseSchema.parse(await response.json());
      setPage(current => ({ usage: [...current.usage, ...next.usage.filter(row => !current.usage.some(item => item.id === row.id))], next_cursor: next.next_cursor }));
    } catch { setError("用量加载失败，请重新登录或稍后重试"); }
    finally { setPending(false); }
  }
  return <section className="panel billing-ledger" aria-label="我的模型用量">
    <div className="panel__heading"><h2>模型用量</h2><small>金额单位：人民币元</small></div>
    <p>Flash Lite 输出用量包含思考 tokens；暂不保证关闭思考参数生效。已扣金额取自钱包流水。</p>
    {!available ? <p role="alert">用量暂不可读，请稍后刷新；不代表没有消费。</p> : page.usage.length === 0 ? <p>暂无用量记录。</p> : <div className="billing-table-wrap" role="region" aria-label="本人模型用量，可横向滚动" tabIndex={0}>
      <table className="billing-table"><caption className="sr-only">本人模型用量</caption><thead><tr><th scope="col">时间</th><th scope="col">模型</th><th scope="col">输入 tokens</th><th scope="col">输出 tokens</th><th scope="col">缓存输入</th><th scope="col">已扣费（元）</th><th scope="col">请求标识（脱敏）</th></tr></thead><tbody>
        {page.usage.map(row => <tr key={row.id}><td>{new Intl.DateTimeFormat("zh-CN", { timeZone: "Asia/Shanghai", dateStyle: "short", timeStyle: "short" }).format(new Date(row.created_at))}</td><td>{row.model}</td><td>{row.prompt_tokens ?? "—"}</td><td>{row.completion_tokens ?? "—"}</td><td>{row.cached_prompt_tokens ?? "—"}</td><td>{row.charged_amount ?? (row.is_billed ? "流水待核对" : "待结算")}</td><td><code>{row.request_id_display}</code></td></tr>)}
      </tbody></table>
    </div>}
    {error && <p role="alert">{error}</p>}
    {page.next_cursor && available && <button className="button button--outline compact" disabled={pending} onClick={() => void more()}>{pending ? "加载中…" : "加载更多用量"}</button>}
  </section>;
}
