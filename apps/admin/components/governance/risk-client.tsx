"use client";
import { FormEvent, useCallback, useEffect, useState } from "react";
import {
  AlertTriangle,
  LoaderCircle,
  RefreshCw,
  ShieldCheck,
} from "lucide-react";
import { ErrorSummary } from "@/components/error-summary";
import { adminPath } from "@/lib/paths";
import type { RiskEvent } from "@/lib/governance-types";
import type { AdminRole } from "@/lib/admin-types";
export function RiskClient({ role }: { role: AdminRole }) {
  const [items, setItems] = useState<RiskEvent[]>([]),
    [status, setStatus] = useState("open"),
    [level, setLevel] = useState(""),
    [loading, setLoading] = useState(true),
    [error, setError] = useState<string | null>(null),
    [reason, setReason] = useState<Record<number, string>>({}),
    [assignee, setAssignee] = useState<Record<number, string>>({}),
    [pending, setPending] = useState<number | null>(null);
  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const q = new URLSearchParams({ limit: "100" });
      if (status) q.set("status", status);
      if (level) q.set("risk_level", level);
      const r = await fetch(adminPath(`/api/risk?${q}`), {
        credentials: "same-origin",
        cache: "no-store",
      });
      const p = await r.json();
      if (!r.ok) throw new Error(p.message || "风险队列加载失败");
      setItems(p.data || []);
    } catch (e) {
      setError(e instanceof Error ? e.message : "风险队列加载失败");
    } finally {
      setLoading(false);
    }
  }, [status, level]);
  useEffect(() => {
    void load();
  }, [load]);
  async function act(
    event: RiskEvent,
    action: "accept" | "assign" | "resolve" | "dismiss",
  ) {
    setPending(event.id);
    setError(null);
    try {
      const r = await fetch(adminPath(`/api/risk/${event.id}/action`), {
        method: "POST",
        credentials: "same-origin",
        headers: { "content-type": "application/json" },
        body: JSON.stringify({
          expected_version: event.version,
          action,
          assignee_id: assignee[event.id] || undefined,
          reason: reason[event.id] || "运营处置",
          resolution: {
            decision: action,
            note: reason[event.id] || "运营处置",
          },
        }),
      });
      const p = await r.json();
      if (!r.ok) throw new Error(p.message || "风险处置失败");
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : "风险处置失败");
    } finally {
      setPending(null);
    }
  }
  return (
    <section className="governance-console">
      <div className="model-toolbar governance-toolbar">
        <select
          aria-label="事件状态"
          value={status}
          onChange={(e) => setStatus(e.target.value)}
        >
          <option value="open">待处置</option>
          <option value="in_review">处理中</option>
          <option value="resolved">已解决</option>
          <option value="dismissed">已驳回</option>
          <option value="">全部状态</option>
        </select>
        <select
          aria-label="风险等级"
          value={level}
          onChange={(e) => setLevel(e.target.value)}
        >
          <option value="">全部等级</option>
          <option value="critical">critical</option>
          <option value="high">high</option>
          <option value="medium">medium</option>
          <option value="low">low</option>
        </select>
        <button className="button button--quiet" onClick={() => void load()}>
          <RefreshCw />
          刷新
        </button>
      </div>
      <ErrorSummary message={error} />
      <div className="data-panel">
        <div className="data-panel__meta">
          <strong>{items.length}</strong> RISK EVENTS · OPTIMISTIC LOCK
        </div>
        {loading ? (
          <div className="table-message">
            <LoaderCircle className="spin" />
            读取权威队列
          </div>
        ) : items.length === 0 ? (
          <div className="table-message">当前筛选没有风险事件</div>
        ) : (
          <div className="governance-list">
            {items.map((item) => (
              <article key={item.id}>
                <div className="governance-item__head">
                  <span className={`risk-dot risk-dot--${item.risk_level}`}>
                    <AlertTriangle />
                  </span>
                  <div>
                    <strong>{item.event_type}</strong>
                    <code>
                      #{item.id} · v{item.version} ·{" "}
                      {item.request_id || "无 request_id"}
                    </code>
                  </div>
                  <span
                    className={`status-badge status-badge--${item.status === "resolved" ? "active" : item.status === "dismissed" ? "disabled" : "pending"}`}
                  >
                    {item.status}
                  </span>
                </div>
                <div className="governance-facts">
                  <span>
                    等级<strong>{item.risk_level}</strong>
                  </span>
                  <span>
                    动作<strong>{item.action_taken}</strong>
                  </span>
                  <span>
                    受理人<strong>{item.assigned_to || "未分配"}</strong>
                  </span>
                  <span>
                    时间
                    <strong>
                      {new Date(item.created_at).toLocaleString("zh-CN")}
                    </strong>
                  </span>
                </div>
                {role === "admin" && (item.status === "open" || item.status === "in_review") && (
                  <div className="governance-actions">
                    <input
                      aria-label="处置原因"
                      placeholder="处置原因（必填）"
                      value={reason[item.id] || ""}
                      onChange={(e) =>
                        setReason((v) => ({ ...v, [item.id]: e.target.value }))
                      }
                    />
                    <input
                      aria-label="转派管理员 ID"
                      placeholder="转派管理员 ID（仅转派）"
                      value={assignee[item.id] || ""}
                      onChange={(e) =>
                        setAssignee((v) => ({
                          ...v,
                          [item.id]: e.target.value,
                        }))
                      }
                    />
                    <div className="button-row">
                      <button
                        className="button button--quiet"
                        disabled={pending === item.id}
                        onClick={() =>
                          void act(
                            item,
                            item.status === "open" ? "accept" : "resolve",
                          )
                        }
                      >
                        <ShieldCheck />
                        {item.status === "open" ? "受理" : "解决"}
                      </button>
                      <button
                        className="button button--quiet"
                        disabled={pending === item.id || !assignee[item.id]}
                        onClick={() => void act(item, "assign")}
                      >
                        转派
                      </button>
                      <button
                        className="button button--quiet"
                        disabled={pending === item.id}
                        onClick={() => void act(item, "dismiss")}
                      >
                        驳回
                      </button>
                    </div>
                  </div>
                )}
              </article>
            ))}
          </div>
        )}
      </div>
    </section>
  );
}
