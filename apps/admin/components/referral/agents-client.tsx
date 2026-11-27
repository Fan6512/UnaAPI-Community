"use client";
import { useCallback, useEffect, useRef, useState } from "react";
import { ChevronLeft, ChevronRight, LoaderCircle, RefreshCw } from "lucide-react";
import { ErrorSummary } from "@/components/error-summary";
import { adminPath } from "@/lib/paths";
import type { AgentRecord } from "@/lib/referral-types";
export function AgentsClient() {
 const [items, setItems] = useState<AgentRecord[]>([]);
 const [offset, setOffset] = useState(0), [status, setStatus] = useState("");
 const [loading, setLoading] = useState(true), [error, setError] = useState<string | null>(null);
 const requestVersion = useRef(0);
 const load = useCallback(async () => {
  const version = ++requestVersion.current;
  setLoading(true); setError(null);
  try {
   const q = new URLSearchParams({ limit: "21", offset: String(offset) });
   if (status) q.set("agent_status", status);
   const response = await fetch(adminPath(`/api/agents?${q}`), { cache: "no-store" });
   const value = await response.json();
   if (requestVersion.current !== version) return;
   if (!response.ok) throw new Error(value.message || "代理读取失败");
   if (!Array.isArray(value.profiles)) throw new Error("代理数据格式异常");
   setItems(value.profiles);
  } catch (e) { if (requestVersion.current !== version) return; setError(e instanceof SyntaxError ? "管理服务暂时不可用，请稍后重试" : e instanceof Error ? e.message : "读取失败"); setItems([]); }
  finally { if (requestVersion.current === version) setLoading(false); }
 }, [offset, status]);
 useEffect(() => { void load(); return () => { requestVersion.current++; }; }, [load]);
 return <section className="governance-console">
  <div className="model-toolbar governance-toolbar"><select aria-label="代理状态筛选" value={status} onChange={e => {setStatus(e.target.value);setOffset(0);}}><option value="">全部状态</option><option value="active">正常</option><option value="paused">暂停</option><option value="revoked">已撤销</option></select><button className="button button--quiet" onClick={() => void load()}><RefreshCw />刷新</button></div>
  <p className="capability-note">代理资料使用当前代理状态契约；佣金统计及管理写操作尚未开放。</p><ErrorSummary message={error} />
  <div className="data-panel"><div className="data-panel__meta">本页 {Math.min(items.length, 20)} 条代理记录</div>
   {loading ? <div className="table-message"><LoaderCircle className="spin" />读取中</div> : error ? null : items.length === 0 ? <div className="table-message">当前筛选没有代理记录</div> :
   <div className="data-table-wrap"><table className="data-table"><thead><tr><th>用户 ID</th><th>邀请码</th><th>状态</th><th>建立时间</th></tr></thead><tbody>{items.slice(0,20).map(item => <tr key={item.user_id}><td><code>{item.user_id}</code></td><td><code>{item.referral_code}</code></td><td>{item.agent_status}</td><td>{new Date(item.created_at).toLocaleString("zh-CN")}</td></tr>)}</tbody></table></div>}
  </div>
  <div className="pagination"><button className="icon-button" aria-label="上一页" disabled={loading || offset === 0} onClick={() => setOffset(offset-20)}><ChevronLeft /></button><span>第 {offset/20+1} 页</span><button className="icon-button" aria-label="下一页" disabled={loading || !!error || items.length <= 20} onClick={() => setOffset(offset+20)}><ChevronRight /></button></div>
 </section>;
}
