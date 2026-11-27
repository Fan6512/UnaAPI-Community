"use client";

import { useEffect, useState } from "react";
import { Brand } from "@/components/brand";
import { RechargeForm } from "@/components/recharge-form";
import { publicRechargeOutputs } from "@/lib/recharge-code";

export function PublicRecharge({ initialCode = "" }: { initialCode?: string }) {
  const [input, setInput] = useState(initialCode);
  const [code, setCode] = useState(initialCode);
  const [recipient, setRecipient] = useState("");
  const [notice, setNotice] = useState("");
  const [busy, setBusy] = useState(false);
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    if (initialCode) return;
    try {
      const saved = sessionStorage.getItem("una-recharge:active-code");
      if (saved && saved.length <= 64) { setInput(saved); setCode(saved); }
    } catch { /* The payer can re-enter the code when storage is unavailable. */ }
  }, [initialCode]);
  useEffect(() => {
    if (!code) return;
    try { sessionStorage.setItem("una-recharge:active-code", code); } catch { /* Current-page payment still works. */ }
    let active = true; setBusy(true); setRecipient(""); setNotice("");
    fetch("/api/public/recharge/resolve", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ code }), cache: "no-store" }).then(async response => {
      if (!response.ok) throw new Error();
      const data = publicRechargeOutputs.resolve.parse(await response.json());
      if (active) setRecipient(data.recipient);
    }).catch(() => { if (active) setNotice("充值码不可用或服务暂时不可用，请核对后重试"); }).finally(() => { if (active) setBusy(false); });
    return () => { active = false; };
  }, [code, attempt]);
  return <main className="billing-content" style={{ maxWidth: 1100, margin: "0 auto", padding: "32px 16px", minWidth: 0 }}>
    <Brand compact />
    {!initialCode && <form onSubmit={event => { event.preventDefault(); setCode(input.trim()); setAttempt(value => value + 1); }} style={{ display: "flex", flexWrap: "wrap", gap: 12 }}>
      <input aria-label="充值码" value={input} onChange={event => setInput(event.target.value)} maxLength={64} placeholder="UNA-XXXX-XXXX-XXXX" required style={{ minWidth: 0, flex: "1 1 240px", padding: 12 }} />
      <button type="submit" className="button button--outline" disabled={busy}>核对充值码</button>
    </form>}
    {(busy || notice) && <p role="status">{busy ? "核对中…" : notice}</p>}
    {code && <RechargeForm key={code} publicCode={code} publicEnabled={Boolean(recipient)} />}
  </main>;
}
