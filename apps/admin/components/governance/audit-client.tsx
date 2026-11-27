"use client";
import { FormEvent, useCallback, useEffect, useState } from "react";
import {
  ChevronDown,
  ChevronUp,
  FileClock,
  LoaderCircle,
  RefreshCw,
} from "lucide-react";
import { ErrorSummary } from "@/components/error-summary";
import { adminPath } from "@/lib/paths";
import type { AuditEntry } from "@/lib/governance-types";
export function AuditClient() {
  const [items, setItems] = useState<AuditEntry[]>([]),
    [filters, setFilters] = useState({
      actor: "",
      action: "",
      resource_type: "",
      outcome: "",
    }),
    [loading, setLoading] = useState(true),
    [error, setError] = useState<string | null>(null),
    [expanded, setExpanded] = useState<number | null>(null);
  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const q = new URLSearchParams({ limit: "100" });
      Object.entries(filters).forEach(([k, v]) => {
        if (v) q.set(k, v);
      });
      const r = await fetch(adminPath(`/api/audit?${q}`), {
        credentials: "same-origin",
        cache: "no-store",
      });
      const p = await r.json();
      if (!r.ok) throw new Error(p.message || "审计日志加载失败");
      setItems(p.data || []);
    } catch (e) {
      setError(e instanceof Error ? e.message : "审计日志加载失败");
    } finally {
      setLoading(false);
    }
  }, [filters]);
  useEffect(() => {
    void load();
  }, [load]);
  return (
    <section className="governance-console">
      <form
        className="logs-filters"
        onSubmit={(e: FormEvent) => {
          e.preventDefault();
          void load();
        }}
      >
        <input
          placeholder="操作者 ID"
          aria-label="操作者 ID"
          value={filters.actor}
          onChange={(e) => setFilters((v) => ({ ...v, actor: e.target.value }))}
        />
        <input
          placeholder="动作，如 task.retry"
          aria-label="审计动作"
          value={filters.action}
          onChange={(e) =>
            setFilters((v) => ({ ...v, action: e.target.value }))
          }
        />
        <input
          placeholder="资源类型"
          aria-label="资源类型"
          value={filters.resource_type}
          onChange={(e) =>
            setFilters((v) => ({ ...v, resource_type: e.target.value }))
          }
        />
        <select
          aria-label="审计结果"
          value={filters.outcome}
          onChange={(e) =>
            setFilters((v) => ({ ...v, outcome: e.target.value }))
          }
        >
          <option value="">全部结果</option>
          <option value="succeeded">succeeded</option>
          <option value="rejected">rejected</option>
          <option value="failed">failed</option>
        </select>
        <button className="button button--quiet" type="submit">
          <RefreshCw />
          查询
        </button>
      </form>
      <div className="capability-note">
        <FileClock />
        只追加、不可删除；before/after 在返回前再次执行敏感字段脱敏。
      </div>
      <ErrorSummary message={error} />
      <div className="data-panel">
        <div className="data-panel__meta">
          <strong>{items.length}</strong> IMMUTABLE COMMAND LOG
        </div>
        {loading ? (
          <div className="table-message">
            <LoaderCircle className="spin" />
            读取审计
          </div>
        ) : (
          <div className="audit-list">
            {items.map((item) => (
              <article key={item.id}>
                <button
                  className="audit-summary"
                  onClick={() =>
                    setExpanded(expanded === item.id ? null : item.id)
                  }
                >
                  <span
                    className={`audit-outcome audit-outcome--${item.outcome}`}
                  />
                  <div>
                    <strong>{item.action}</strong>
                    <code>
                      {item.resource_type}/{item.resource_id} · #{item.id}
                    </code>
                  </div>
                  <span>
                    {item.actor_role || "system"}
                    <small>{item.actor_user_id || "系统"}</small>
                  </span>
                  <time>
                    {new Date(item.created_at).toLocaleString("zh-CN")}
                  </time>
                  {expanded === item.id ? <ChevronUp /> : <ChevronDown />}
                </button>
                {expanded === item.id && (
                  <div className="audit-detail">
                    <div>
                      <span>原因</span>
                      <strong>{item.reason || "—"}</strong>
                    </div>
                    <div>
                      <span>结果 / 资源版本</span>
                      <strong>
                        {item.outcome} / {item.resource_version ?? "—"}
                      </strong>
                    </div>
                    <div>
                      <span>Request ID / IP</span>
                      <strong>
                        {item.request_id || "—"} / {item.ip || "—"}
                      </strong>
                    </div>
                    <pre>
                      {JSON.stringify(
                        { before: item.before, after: item.after },
                        null,
                        2,
                      )}
                    </pre>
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
