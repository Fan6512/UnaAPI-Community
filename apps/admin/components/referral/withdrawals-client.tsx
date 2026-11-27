"use client";
import { useCallback, useEffect, useRef, useState } from "react";
import { ChevronLeft, ChevronRight, LoaderCircle, RefreshCw } from "lucide-react";
import { ErrorSummary } from "@/components/error-summary";
import { adminPath } from "@/lib/paths";
import type { WithdrawalRecord } from "@/lib/referral-types";
export function WithdrawalsClient() {
 const [items, setItems] = useState<WithdrawalRecord[]>([]);
 const [offset, setOffset] = useState(0), [status, setStatus] = useState("");
 const [loading, setLoading] = useState(true), [error, setError] = useState<string | null>(null);
 const requestVersion = useRef(0);
 const load = useCallback(async () => {
  const version = ++requestVersion.current;
  setLoading(true); setError(null);
  try {
   const q = new URLSearchParams({ limit: "21", offset: String(offset) });
   if (status) q.set("status", status);
   const response = await fetch(adminPath(`/api/withdrawals?${q}`), { cache: "no-store" });
   const value = await response.json();
   if (requestVersion.current !== version) return;
   if (!response.ok) throw new Error(value.message || "提现历史读取失败");
   if (!Array.isArray(value.withdrawals)) throw new Error("提现历史数据格式异常");
   setItems(value.withdrawals);
  } catch (e) { if (requestVersion.current !== version) return; setError(e instanceof SyntaxError ? "管理服务暂时不可用，请稍后重试" : e instanceof Error ? e.message : "读取失败"); setItems([]); }
  finally { if (requestVersion.current === version) setLoading(false); }
 }, [offset, status]);
 useEffect(() => { void load(); return () => { requestVersion.current++; }; }, [load]);
 return <section className="governance-console">
  <div className="model-toolbar governance-toolbar"><select aria-label="提现历史状态筛选" value={status} onChange={e => {setStatus(e.target.value);setOffset(0);}}><option value="">全部状态</option><option value="pending_review">待审核</option><option value="approved">已通过</option><option value="rejected">已拒绝</option><option value="paid">已打款</option></select><button className="button button--quiet" onClick={() => void load()}><RefreshCw />刷新</button></div>
  <p className="capability-note">此处仅查看旧佣金提现历史；旧佣金审核与打款操作已停用。</p><ErrorSummary message={error} />
  <div className="data-panel"><div className="data-panel__meta">本页 {Math.min(items.length, 20)} 条提现历史记录</div>
   {loading ? <div className="table-message"><LoaderCircle className="spin" />读取中</div> : error ? null : items.length === 0 ? <div className="table-message">当前筛选没有提现历史记录</div> :
   <div className="data-table-wrap"><table className="data-table"><thead><tr><th>用户 ID</th><th>金额</th><th>收款账户（脱敏）</th><th>状态</th><th>申请时间</th></tr></thead><tbody>{items.slice(0,20).map(item => <tr key={item.id}><td><code>{item.user_id}</code></td><td>¥ {item.amount}</td><td>{item.payee_account_masked}</td><td>{item.status}</td><td>{new Date(item.created_at).toLocaleString("zh-CN")}</td></tr>)}</tbody></table></div>}
  </div>
  <div className="pagination"><button className="icon-button" aria-label="上一页" disabled={loading || offset === 0} onClick={() => setOffset(offset-20)}><ChevronLeft /></button><span>第 {offset/20+1} 页</span><button className="icon-button" aria-label="下一页" disabled={loading || !!error || items.length <= 20} onClick={() => setOffset(offset+20)}><ChevronRight /></button></div>
 </section>;
}
