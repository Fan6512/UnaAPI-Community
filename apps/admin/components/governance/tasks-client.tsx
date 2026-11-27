"use client";
import { useCallback, useEffect, useState } from "react";
import { Ban, LoaderCircle, RefreshCw, RotateCcw } from "lucide-react";
import { ErrorSummary } from "@/components/error-summary";
import { adminPath } from "@/lib/paths";
import type { AdminTask } from "@/lib/governance-types";
import type { AdminRole } from "@/lib/admin-types";
export function TasksClient({ role }: { role: AdminRole }) {
  const [items, setItems] = useState<AdminTask[]>([]),
    [status, setStatus] = useState(""),
    [loading, setLoading] = useState(true),
    [error, setError] = useState<string | null>(null),
    [reason, setReason] = useState<Record<string, string>>({}),
    [pending, setPending] = useState<string | null>(null);
  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const q = new URLSearchParams({ limit: "100" });
      if (status) q.set("status", status);
      const r = await fetch(adminPath(`/api/tasks?${q}`), {
        credentials: "same-origin",
        cache: "no-store",
      });
      const p = await r.json();
      if (!r.ok) throw new Error(p.message || "任务队列加载失败");
      setItems(p.data || []);
    } catch (e) {
      setError(e instanceof Error ? e.message : "任务队列加载失败");
    } finally {
      setLoading(false);
    }
  }, [status]);
  useEffect(() => {
    void load();
  }, [load]);
  async function retry(item: AdminTask) {
    setPending(item.id);
    setError(null);
    try {
      const r = await fetch(adminPath(`/api/tasks/${item.id}/retry`), {
        method: "POST",
        credentials: "same-origin",
        headers: { "content-type": "application/json" },
        body: JSON.stringify({ reason: reason[item.id] || "人工重试" }),
      });
      const p = await r.json();
      if (!r.ok) throw new Error(p.message || "任务重试失败");
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : "任务重试失败");
    } finally {
      setPending(null);
    }
  }
  return (
    <section className="governance-console">
      <div className="model-toolbar governance-toolbar">
        <select
          aria-label="任务状态"
          value={status}
          onChange={(e) => setStatus(e.target.value)}
        >
          <option value="">全部状态</option>
          {["dead_letter", "retry", "processing", "pending", "completed"].map(
            (v) => (
              <option key={v}>{v}</option>
            ),
          )}
        </select>
        <button className="button button--quiet" onClick={() => void load()}>
          <RefreshCw />
          刷新
        </button>
      </div>
      <div className="capability-note">
        <Ban />
        当前仅管理已落库的 outbox 任务；未启用的原生 async_tasks
        不伪造查询或取消能力。
      </div>
      <ErrorSummary message={error} />
      <div className="data-panel">
        <div className="data-panel__meta">
          <strong>{items.length}</strong> AUTHORITATIVE OUTBOX TASKS
        </div>
        {loading ? (
          <div className="table-message">
            <LoaderCircle className="spin" />
            读取任务
          </div>
        ) : (
          <div className="governance-list">
            {items.map((item) => (
              <article key={item.id}>
                <div className="governance-item__head">
                  <div>
                    <strong>{item.event_type}</strong>
                    <code>{item.id}</code>
                  </div>
                  <span
                    className={`status-badge status-badge--${item.status === "completed" ? "active" : item.status === "dead_letter" ? "disabled" : "pending"}`}
                  >
                    {item.status}
                  </span>
                </div>
                <div className="governance-facts">
                  <span>
                    聚合<strong>{item.aggregate_type}</strong>
                  </span>
                  <span>
                    资源<strong>{item.aggregate_id}</strong>
                  </span>
                  <span>
                    尝试<strong>{item.attempts}</strong>
                  </span>
                  <span>
                    可取消<strong>否</strong>
                  </span>
                </div>
                {item.last_error && (
                  <p className="redacted-error">{item.last_error}</p>
                )}
                {role === "admin" && item.can_retry && (
                  <div className="governance-actions governance-actions--single">
                    <input
                      placeholder="重试原因"
                      value={reason[item.id] || ""}
                      onChange={(e) =>
                        setReason((v) => ({ ...v, [item.id]: e.target.value }))
                      }
                    />
                    <button
                      className="button button--quiet"
                      disabled={pending === item.id}
                      onClick={() => void retry(item)}
                    >
                      {pending === item.id ? (
                        <LoaderCircle className="spin" />
                      ) : (
                        <RotateCcw />
                      )}
                      重试
                    </button>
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
