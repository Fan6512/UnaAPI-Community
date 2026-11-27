"use client";

import { useEffect, useRef, useState } from "react";
import type { FormEvent } from "react";
import { Check, KeyRound } from "lucide-react";
import {
  deriveUIState,
  isAPIKeyItem,
  isOperationStatus,
  needsPolling,
  type APIKeyItem,
  type OperationStatus,
  type UIState,
} from "@/components/api-key-types";
import { copyText } from "@/lib/copy-text";

type KeyRow = { item: APIKeyItem; operationStatus?: OperationStatus };
type PollIntervals = { fast: number; slow: number };

const DEFAULT_POLL_INTERVALS: PollIntervals = { fast: 2000, slow: 5000 };
const POLL_FAST_TICKS = 5;
const POLL_MAX_CONSECUTIVE_ERRORS = 3;

export function APIKeyManager({
  initialKeys,
  initialError = "",
  pollIntervals = DEFAULT_POLL_INTERVALS,
}: {
  initialKeys: APIKeyItem[];
  initialError?: string;
  pollIntervals?: PollIntervals;
}) {
  const [rows, setRows] = useState<KeyRow[]>(() => initialKeys.map((item) => ({ item })));
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  const [consumeBusyId, setConsumeBusyId] = useState<string | null>(null);
  const [error, setError] = useState(initialError);
  const [notice, setNotice] = useState("");
  const [secret, setSecret] = useState<{ keyId: string; value: string } | null>(null);
  const [copied, setCopied] = useState(false);
  const [now, setNow] = useState(Date.now);
  const [pollTick, setPollTick] = useState(0);
  const [pollPaused, setPollPaused] = useState(false);
  const pollErrorsRef = useRef(0);
  const dialogRef = useRef<HTMLElement | null>(null);

  const states = new Map<string, UIState>(rows.map((row) => [row.item.id, deriveUIState(row.item, row.operationStatus, now)]));
  const pollingIds = rows.filter((row) => needsPolling(states.get(row.item.id) ?? "issuing")).map((row) => row.item.id);
  const pollKey = pollingIds.join(",");
  const nextDeliveryExpiry = rows.reduce<number | null>((earliest, row) => {
    if (row.item.status !== "active" || row.item.delivery_status !== "ready" || !row.item.delivery_expires_at) return earliest;
    const expiresAt = Date.parse(row.item.delivery_expires_at);
    if (!Number.isFinite(expiresAt) || expiresAt <= now) return earliest;
    return earliest === null || expiresAt < earliest ? expiresAt : earliest;
  }, null);

  useEffect(() => {
    if (nextDeliveryExpiry === null) return;
    // 到达服务端领取截止时间后刷新派生状态，避免页面继续展示可领取操作。
    const timer = setTimeout(() => setNow(Date.now()), Math.max(0, nextDeliveryExpiry - Date.now() + 1));
    return () => clearTimeout(timer);
  }, [nextDeliveryExpiry]);

  useEffect(() => {
    if (pollPaused || pollKey === "") return;
    const ids = pollKey.split(",");
    const controller = new AbortController();
    let cancelled = false;
    const delay = pollTick < POLL_FAST_TICKS ? pollIntervals.fast : pollIntervals.slow;
    const timer = setTimeout(async () => {
      const updates: { id: string; item: APIKeyItem; operationStatus: OperationStatus }[] = [];
      let failed = false;
      for (const id of ids) {
        try {
          const response = await fetch("/api/keys/" + encodeURIComponent(id), { cache: "no-store", signal: controller.signal });
          if (response.status === 401) {
            window.location.assign("/api/auth/session?return=/console/keys");
            return;
          }
          const payload = (await response.json().catch(() => null)) as { api_key?: unknown; operation_status?: unknown } | null;
          if (!response.ok || !payload || !isAPIKeyItem(payload.api_key) || !isOperationStatus(payload.operation_status)) {
            failed = true;
            continue;
          }
          updates.push({ id, item: payload.api_key, operationStatus: payload.operation_status });
        } catch {
          if (!cancelled) failed = true;
        }
      }
      if (cancelled) return;
      if (updates.length > 0) {
        setRows((current) => current.map((row) => {
          const update = updates.find((value) => value.id === row.item.id);
          return update ? { item: update.item, operationStatus: update.operationStatus } : row;
        }));
      }
      pollErrorsRef.current = failed ? pollErrorsRef.current + 1 : 0;
      if (pollErrorsRef.current >= POLL_MAX_CONSECUTIVE_ERRORS) {
        setPollPaused(true);
        setError("状态查询暂时失败。请点击“重试查询”继续。");
        return;
      }
      setPollTick((value) => value + 1);
    }, delay);
    return () => {
      cancelled = true;
      controller.abort();
      clearTimeout(timer);
    };
  }, [pollKey, pollTick, pollPaused, pollIntervals.fast, pollIntervals.slow]);

  useEffect(() => {
    if (!secret) return;
    // consume 成功后触发按钮与弹窗在同一次 commit 中卸载/挂载，此时 activeElement
    // 往往已经被浏览器重置为 body——body 不是有效的还原目标，需排除。
    const active = document.activeElement;
    const previous = active instanceof HTMLElement && active !== document.body ? active : null;
    dialogRef.current?.focus();
    function onKeyDown(event: KeyboardEvent) {
      if (event.key === "Escape") {
        closeSecret();
        return;
      }
      // 弹窗展示的是仅此一次的完整密钥：把 Tab 焦点锁在弹窗内，防止键盘用户
      // 在未确认保存前切到背景页面误操作。
      if (event.key !== "Tab") return;
      const dialog = dialogRef.current;
      if (!dialog) return;
      const focusable = Array.from(dialog.querySelectorAll<HTMLElement>('button, [href], input, select, textarea, [tabindex]:not([tabindex="-1"])'))
        .filter((element) => !element.hasAttribute("disabled") && element.getAttribute("aria-hidden") !== "true");
      if (focusable.length === 0) {
        event.preventDefault();
        dialog.focus();
        return;
      }
      const first = focusable[0];
      const last = focusable[focusable.length - 1];
      const active = document.activeElement;
      const activeInDialog = active instanceof HTMLElement && dialog.contains(active);
      if (event.shiftKey) {
        if (!activeInDialog || active === first || active === dialog) {
          event.preventDefault();
          last.focus();
        }
      } else if (!activeInDialog || active === last) {
        event.preventDefault();
        first.focus();
      }
    }
    document.addEventListener("keydown", onKeyDown);
    const keyId = secret.keyId;
    return () => {
      document.removeEventListener("keydown", onKeyDown);
      // 还原目标缺失或已卸载时，退回聚焦对应密钥卡片，
      // 让键盘/读屏用户停留在原上下文而不是丢焦到 body。
      if (previous?.isConnected) {
        previous.focus();
      } else {
        document.querySelector<HTMLElement>(`[data-key-card="${keyId}"]`)?.focus();
      }
    };
  }, [secret !== null]);

  function resumePolling() {
    pollErrorsRef.current = 0;
    setPollPaused(false);
    setPollTick(0);
  }

  async function createKey(event: FormEvent) {
    event.preventDefault();
    const clean = name.trim();
    if (!clean) {
      setError("请输入便于识别的密钥名称");
      return;
    }
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const response = await fetch("/api/keys", {
        method: "POST",
        headers: { "content-type": "application/json" },
        body: JSON.stringify({ name: clean }),
        cache: "no-store",
      });
      if (response.status === 401) {
        window.location.assign("/api/auth/session?return=/console/keys");
        return;
      }
      const payload = (await response.json().catch(() => null)) as { api_key_id?: unknown; message?: unknown } | null;
      if (response.status !== 202 || !payload || typeof payload.api_key_id !== "string") {
        throw new Error(messageOf(payload, "密钥创建失败"));
      }
      const createdAt = new Date().toISOString();
      const placeholder: APIKeyItem = {
        id: payload.api_key_id,
        name: clean,
        status: "pending",
        delivery_status: "not_ready",
        created_at: createdAt,
        updated_at: createdAt,
      };
      setRows((current) => [{ item: placeholder }, ...current.filter((row) => row.item.id !== placeholder.id)]);
      setName("");
      setNotice("创建请求已受理，密钥正在异步签发…");
      resumePolling();
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : "密钥创建失败");
    } finally {
      setBusy(false);
    }
  }

  async function consumeSecret(item: APIKeyItem) {
    if (consumeBusyId !== null) return;
    setConsumeBusyId(item.id);
    setError("");
    setNotice("");
    try {
      const response = await fetch("/api/keys/" + encodeURIComponent(item.id) + "/consume", { method: "POST", cache: "no-store" });
      if (response.status === 401) {
        window.location.assign("/api/auth/session?return=/console/keys");
        return;
      }
      const payload = (await response.json().catch(() => null)) as { key?: unknown; code?: unknown; message?: unknown } | null;
      if (response.status === 200 && payload && typeof payload.key === "string") {
        const value = payload.key;
        setSecret({ keyId: item.id, value });
        setRows((current) => current.map((row) => (row.item.id === item.id ? { ...row, item: { ...row.item, delivery_status: "consumed" } } : row)));
        return;
      }
      if (response.status === 202) {
        setNotice("密钥交付正在恢复，请稍后再点击领取；系统不会重复签发。");
        return;
      }
      if (response.status === 409) {
        setError("该密钥已被领取或当前状态不允许领取。如已遗失，请吊销后重新创建。");
        await refreshRow(item.id);
        return;
      }
      if (response.status === 410) {
        setError("领取窗口已过期，无法再查看该密钥。请吊销后重新创建。");
        setRows((current) => current.map((row) => (row.item.id === item.id ? { ...row, item: { ...row.item, delivery_status: "expired" } } : row)));
        return;
      }
      setError(messageOf(payload, "领取失败，请稍后重试"));
    } catch {
      setError("领取失败，请检查网络后重试");
    } finally {
      setConsumeBusyId(null);
    }
  }

  async function refreshRow(id: string) {
    try {
      const response = await fetch("/api/keys/" + encodeURIComponent(id), { cache: "no-store" });
      const payload = (await response.json().catch(() => null)) as { api_key?: unknown; operation_status?: unknown } | null;
      if (!response.ok || !payload || !isAPIKeyItem(payload.api_key) || !isOperationStatus(payload.operation_status)) return;
      const item = payload.api_key;
      const operationStatus = payload.operation_status;
      setRows((current) => current.map((row) => (row.item.id === id ? { item, operationStatus } : row)));
    } catch {
      // 单次刷新失败不打断用户；轮询与手动重试仍可恢复状态。
    }
  }

  async function revoke(item: APIKeyItem) {
    const state = states.get(item.id);
    if (state === "revoked" || state === "revoking") return;
    if (!window.confirm("吊销后此密钥将无法再次使用，是否继续？")) return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const response = await fetch("/api/keys/" + encodeURIComponent(item.id), { method: "DELETE", cache: "no-store" });
      if (response.status === 401) {
        window.location.assign("/api/auth/session?return=/console/keys");
        return;
      }
      const payload = (await response.json().catch(() => null)) as { api_key?: unknown; operation_status?: unknown; message?: unknown } | null;
      const revokedItem = payload?.api_key;
      if (response.status !== 202 || !isAPIKeyItem(revokedItem)) {
        throw new Error(messageOf(payload, "密钥吊销失败"));
      }
      const operationStatusValue = payload?.operation_status;
      const operationStatus = isOperationStatus(operationStatusValue) ? operationStatusValue : undefined;
      setRows((current) => current.map((row) => (row.item.id === item.id ? { item: revokedItem, operationStatus } : row)));
      setNotice("吊销请求已提交，正在异步处理…");
      resumePolling();
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : "密钥吊销失败");
    } finally {
      setBusy(false);
    }
  }

  async function copySecret() {
    if (!secret) return;
    try {
      await copyText(secret.value);
      setCopied(true);
    } catch {
      setError("复制失败，请手动选择并复制密钥");
    }
  }

  function closeSecret() {
    setSecret(null);
    setCopied(false);
  }

  const activeCount = rows.filter((row) => row.item.status === "active").length;
  return <>
    <div className="keys-heading">
      <div><span className="eyebrow">API KEYS</span><h1>API 密钥</h1><p>创建和吊销用于调用 UnaAPI 的密钥。密钥异步签发，签发完成后可领取一次完整密钥。</p></div>
      <form className="key-create" onSubmit={createKey}><label htmlFor="key-name">密钥名称</label><div><input id="key-name" maxLength={100} value={name} onChange={(event) => setName(event.target.value)} placeholder="例如：生产服务" autoComplete="off"/><button className="button button--dark compact" disabled={busy}>创建密钥</button></div></form>
    </div>
    <div className="key-summary"><span><b>{activeCount}</b> 个活跃密钥</span><span>完整密钥仅可领取一次</span><span>上游管理端点不对浏览器开放</span></div>
    {error && <p className="form-error key-error" role="alert">{error}</p>}
    {notice && <p className="key-notice" role="status">{notice}</p>}
    {pollPaused && <button className="button compact" onClick={resumePolling}>重试查询</button>}
    <section className="panel keys-panel">
      <div className="panel__heading"><div><span>你的密钥</span><small>SECRET MANAGEMENT</small></div><small>仅显示前缀与末 8 位</small></div>
      {rows.length === 0 ? <div className="keys-empty"><b>还没有 API Key</b><p>创建后密钥会异步签发，签发完成即可领取。</p></div> : <div className="key-list">
        {rows.map(({ item }) => {
          const state = states.get(item.id) ?? "issuing";
          return <article key={item.id} data-key-card={item.id} tabIndex={-1} className={state === "revoked" ? "revoked" : ""}>
            <div className="key-main"><span className="key-icon"><KeyRound size={16} strokeWidth={1.9} aria-hidden /></span><div><strong>{item.name}</strong><code>{item.key_prefix && item.key_suffix ? `${item.key_prefix}••••••••${item.key_suffix}` : "sk-una-••••••••"}</code></div></div>
            <div className="key-meta">
              <span className={"status-pill " + pillClass(state)}>{stateLabel(state)}</span>
              {state === "claimable" && item.delivery_expires_at && <span>领取截止 {formatTime(item.delivery_expires_at)}</span>}
              {state === "issue_failed" && item.last_error_code && <span>错误码 {item.last_error_code}</span>}
              {(state === "issue_failed" || state === "delivery_expired") && <span>请吊销后重新创建</span>}
              <span>创建于 {formatDate(item.created_at)}</span>
              <span>{item.last_used_at ? "最近使用 " + formatDate(item.last_used_at) : "尚未使用"}</span>
            </div>
            <div className="key-actions">
              {state === "claimable" && <button className="button button--dark compact" disabled={consumeBusyId !== null} onClick={() => consumeSecret(item)}>{consumeBusyId === item.id ? "领取中…" : "查看并复制密钥"}</button>}
              <button className="danger-button" disabled={busy || state === "revoked" || state === "revoking"} onClick={() => revoke(item)}>{state === "revoked" ? "已吊销" : state === "revoking" ? "吊销中" : "吊销"}</button>
            </div>
          </article>;
        })}
      </div>}
    </section>
    <section className="key-security-note"><b>安全提示</b><p>不要把密钥放入浏览器前端代码、公开仓库、URL 或聊天记录。完整密钥只能领取一次；如果遗失，请吊销后重新创建。</p></section>
    {secret && <div className="key-modal-backdrop" role="presentation"><section ref={dialogRef} tabIndex={-1} className="key-modal" role="dialog" aria-modal="true" aria-labelledby="claimed-key-title">
      <span className="key-modal__icon"><Check size={18} strokeWidth={2.4} aria-hidden /></span><h2 id="claimed-key-title">密钥已领取</h2><p>这是唯一一次显示完整密钥。请立即复制并保存到安全的 Secret Manager。</p>
      <div className="revealed-key"><code>{secret.value}</code><button onClick={copySecret}>{copied ? "已复制" : "复制"}</button></div>
      <p className="key-modal__warning">关闭此窗口后，UnaAPI 无法恢复或再次显示该密钥。</p>
      <button className="button button--dark" onClick={closeSecret}>我已安全保存</button>
    </section></div>}
  </>;
}

function messageOf(payload: unknown, fallback: string) {
  if (!payload || typeof payload !== "object") return fallback;
  const message = (payload as { message?: unknown }).message;
  return typeof message === "string" && message.length <= 200 ? message : fallback;
}
function stateLabel(state: UIState) {
  switch (state) {
    case "issuing": return "签发中";
    case "issue_failed": return "签发失败";
    case "claimable": return "待领取";
    case "in_use": return "使用中";
    case "delivery_expired": return "领取已过期";
    case "revoking": return "吊销中";
    case "revoked": return "已吊销";
  }
}
function pillClass(state: UIState) {
  switch (state) {
    case "in_use": return "active";
    case "revoked": return "revoked";
    case "claimable": return "claimable";
    case "issue_failed":
    case "delivery_expired": return "failed";
    default: return "pending";
  }
}
function formatDate(value: string) {
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? "—" : new Intl.DateTimeFormat("zh-CN", { year: "numeric", month: "2-digit", day: "2-digit" }).format(date);
}
function formatTime(value: string) {
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? "—" : new Intl.DateTimeFormat("zh-CN", { hour: "2-digit", minute: "2-digit" }).format(date);
}
