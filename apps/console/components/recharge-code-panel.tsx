"use client";

import { useEffect, useState } from "react";
import { QRCodeSVG } from "qrcode.react";
import { codeRecordsSchema, ownerCodeSchema, type OwnerCode } from "@/lib/recharge-code";
import { copyText } from "@/lib/copy-text";

export function RechargeCodePanel() {
  const [code, setCode] = useState<OwnerCode>(null);
  const [records, setRecords] = useState<{ amount: number; credited_at: string; reference: string; status: "credited" }[]>([]);
  const [busy, setBusy] = useState(true);
  const [ready, setReady] = useState(false);
  const [notice, setNotice] = useState("");
  const [link, setLink] = useState("");
  const display = code ? `UNA-${code.code.slice(0, 4)}-${code.code.slice(4, 8)}-${code.code.slice(8)}` : "";
  useEffect(() => { setLink(display ? `${window.location.origin}/r/${display}` : ""); }, [display]);
  async function load() {
    const [codeResponse, recordsResponse] = await Promise.all([fetch("/api/recharge-code", { cache: "no-store" }), fetch("/api/recharge-code/records", { cache: "no-store" })]);
    if (!codeResponse.ok || !recordsResponse.ok) throw new Error();
    setCode(ownerCodeSchema.parse(await codeResponse.json()).code);
    setRecords(codeRecordsSchema.parse(await recordsResponse.json()).records);
    setReady(true);
  }
  useEffect(() => { load().catch(() => setNotice("充值码暂不可读，请稍后刷新")).finally(() => setBusy(false)); }, []);
  async function change(action: "create" | "disable" | "rotate") {
    if (busy) return;
    if (action !== "create" && !window.confirm(action === "disable" ? "停用后旧码不能用于新订单，已创建的付款码仍可支付。确认停用？" : "重新生成会永久停用旧码。已创建的付款码仍可支付。确认继续？")) return;
    setBusy(true); setNotice("");
    try {
      const response = await fetch("/api/recharge-code", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ action }) });
      if (!response.ok) throw new Error();
      setCode(ownerCodeSchema.parse(await response.json()).code);
      setNotice(action === "disable" ? "已停用" : "充值码已生成");
    } catch { setNotice("操作未确认成功，请刷新后核对"); }
    finally { setBusy(false); }
  }
  async function copy(value: string) { try { await copyText(value); setNotice("已复制"); } catch { setNotice("复制失败，请手动复制"); } }
  return <section className="panel billing-ledger" aria-label="我的持久充值码">
    <div className="panel__heading"><h2>持久充值码</h2><button type="button" disabled={busy} className="button button--outline compact" onClick={() => { setBusy(true); load().catch(() => setNotice("刷新失败")).finally(() => setBusy(false)); }}>刷新</button></div>
    <p>分享给任何人即可免登录付款。通过充值码到账的资金计入活动余额，包括本人付款；仅用于 API 消费，不可退款、提现或产生返利。</p>
    {code ? <div style={{ display: "flex", flexWrap: "wrap", gap: 20, alignItems: "center" }}>
      {link && <QRCodeSVG value={link} size={176} marginSize={4} title="充值码分享链接二维码" />}
      <div style={{ minWidth: 0, overflowWrap: "anywhere" }}><p><strong>{display}</strong></p><p>{link}</p>
        <button type="button" className="button button--outline compact" onClick={() => void copy(display)}>复制充值码</button>{" "}
        <button type="button" className="button button--outline compact" disabled={!link} onClick={() => void copy(link)}>复制链接</button>{" "}
        <button type="button" className="button button--outline compact" disabled={busy} onClick={() => void change("rotate")}>重新生成</button>{" "}
        <button type="button" className="button button--outline compact" disabled={busy} onClick={() => void change("disable")}>停用</button>
      </div>
    </div> : ready && <button type="button" className="button button--outline compact" disabled={busy} onClick={() => void change("create")}>生成充值码</button>}
    <p role="status">{busy ? "加载中…" : notice}</p>
    <h3>充值码到账记录</h3>
    {ready && records.length === 0 ? <p>暂无充值码到账记录。</p> : <div className="billing-table-wrap"><table className="billing-table"><thead><tr><th>到账时间</th><th>金额（元）</th><th>订单尾号</th><th>状态</th></tr></thead><tbody>{records.map((record, i) => <tr key={`${record.credited_at}:${i}`}><td>{new Date(record.credited_at).toLocaleString("zh-CN")}</td><td>{(record.amount / 100).toFixed(2)}</td><td>{record.reference}</td><td>已到账</td></tr>)}</tbody></table></div>}
    {records.length === 100 && <p>显示最近 100 条到账记录。</p>}
  </section>;
}
