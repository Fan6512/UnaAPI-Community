"use client";
import * as Dialog from "@radix-ui/react-dialog";
import { useCallback, useEffect, useState } from "react";
import {
  ChevronRight,
  FileWarning,
  LoaderCircle,
  RefreshCw,
  Search,
  X,
} from "lucide-react";
import { ErrorSummary } from "@/components/error-summary";
import type {
  AdminOperation,
  AdminRequestLog,
  AdminRequestPage,
  RequestStatus,
} from "@/lib/log-types";
import { adminPath } from "@/lib/paths";

const empty: AdminRequestPage = { items: [], from: "", to: "" };
export function LogsClient() {
  const [tab, setTab] = useState<"requests" | "operations">("requests");
  const [page, setPage] = useState(empty);
  const [ops, setOps] = useState<AdminOperation[]>([]);
  const [search, setSearch] = useState("");
  const [status, setStatus] = useState<"" | RequestStatus>("");
  const [userID, setUserID] = useState("");
  const [apiKeyID, setAPIKeyID] = useState("");
  const [model, setModel] = useState("");
  const [channel, setChannel] = useState("");
  const [requestType, setRequestType] = useState("");
  const [from, setFrom] = useState("");
  const [to, setTo] = useState("");
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [detail, setDetail] = useState<AdminRequestLog | null>(null);
  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      if (tab === "operations") {
        const r = await fetch(adminPath("/api/operations?limit=50"), {
          cache: "no-store",
        });
        const p = await r.json();
        if (!r.ok) throw new Error(p.message || "异常队列加载失败");
        setOps(p.data || []);
      } else {
        const q = new URLSearchParams({ limit: "50" });
        if (search.trim()) q.set("request_id", search.trim());
        if (status) q.set("status", status);
        if (userID.trim()) q.set("user_id", userID.trim());
        if (apiKeyID.trim()) q.set("api_key_id", apiKeyID.trim());
        if (model.trim()) q.set("model", model.trim());
        if (channel.trim()) q.set("channel", channel.trim());
        if (requestType) q.set("type", requestType);
        if (from) q.set("from", new Date(from).toISOString());
        if (to) q.set("to", new Date(to).toISOString());
        const r = await fetch(`${adminPath("/api/requests")}?${q}`, {
          cache: "no-store",
        });
        const p = await r.json();
        if (!r.ok || !p.data) throw new Error(p.message || "请求日志加载失败");
        setPage(p.data);
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : "日志加载失败");
    } finally {
      setLoading(false);
    }
  }, [
    tab,
    search,
    status,
    userID,
    apiKeyID,
    model,
    channel,
    requestType,
    from,
    to,
  ]);
  useEffect(() => {
    void load();
  }, [load]);
  async function open(id: string) {
    setError(null);
    const r = await fetch(adminPath(`/api/requests/${id}`), {
      cache: "no-store",
    });
    const p = await r.json();
    if (!r.ok) {
      setError(p.message || "请求详情加载失败");
      return;
    }
    setDetail(p.data);
  }
  return (
    <section className="logs-console">
      <div className="logs-tabs">
        <button
          className={tab === "requests" ? "is-active" : ""}
          onClick={() => setTab("requests")}
        >
          请求事实
        </button>
        <button
          className={tab === "operations" ? "is-active" : ""}
          onClick={() => setTab("operations")}
        >
          异常队列
        </button>
      </div>
      <div className="model-toolbar logs-toolbar">
        <label className="search-control">
          <Search />
          <input
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            aria-label="请求 ID / 上游日志 ID"
            placeholder="请求 ID / 上游日志 ID"
            disabled={tab === "operations"}
          />
        </label>
        <select
          aria-label="请求状态"
          value={status}
          onChange={(e) => setStatus(e.target.value as "" | RequestStatus)}
          disabled={tab === "operations"}
        >
          <option value="">全部状态</option>
          <option value="success">成功</option>
          <option value="failed">失败</option>
          <option value="timeout">超时</option>
        </select>
        <button className="button button--quiet" onClick={() => void load()}>
          <RefreshCw className={loading ? "spin" : ""} />
          刷新
        </button>
      </div>
      {tab === "requests" && (
        <div className="logs-filters">
          <input
            value={userID}
            onChange={(e) => setUserID(e.target.value)}
            placeholder="用户 ID"
            aria-label="用户 ID"
          />
          <input
            value={apiKeyID}
            onChange={(e) => setAPIKeyID(e.target.value)}
            placeholder="API Key ID"
            aria-label="API Key ID"
          />
          <input
            value={model}
            onChange={(e) => setModel(e.target.value)}
            placeholder="公开模型"
            aria-label="公开模型"
          />
          <input
            value={channel}
            onChange={(e) => setChannel(e.target.value)}
            placeholder="渠道名称"
            aria-label="渠道名称"
          />
          <select
            aria-label="请求类型"
            value={requestType}
            onChange={(e) => setRequestType(e.target.value)}
          >
            <option value="">全部类型</option>
            <option value="chat">对话</option>
            <option value="image">图片</option>
            <option value="video">视频</option>
            <option value="embedding">向量</option>
            <option value="audio_speech">语音合成</option>
            <option value="audio_transcription">语音转写</option>
            <option value="other">其他</option>
          </select>
          <label>
            <span>开始</span>
            <input
              type="datetime-local"
              value={from}
              onChange={(e) => setFrom(e.target.value)}
            />
          </label>
          <label>
            <span>结束</span>
            <input
              type="datetime-local"
              value={to}
              onChange={(e) => setTo(e.target.value)}
            />
          </label>
        </div>
      )}
      <ErrorSummary message={error} />
      {loading ? (
        <div className="table-message">
          <LoaderCircle className="spin" />
          读取日志
        </div>
      ) : tab === "requests" ? (
        <div className="data-table-wrap">
          <table className="data-table logs-table">
            <thead>
              <tr>
                <th>时间 / 请求</th>
                <th>模型 / 渠道</th>
                <th>用量</th>
                <th>费用解释</th>
                <th>状态</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {page.items.length === 0 && <tr><td colSpan={6}><div className="table-message">没有符合条件的请求日志</div></td></tr>}
              {page.items.map((v) => (
                <tr key={v.id}>
                  <td>
                    <strong>
                      {new Date(v.created_at).toLocaleString("zh-CN")}
                    </strong>
                    <code>{v.id}</code>
                  </td>
                  <td>
                    <strong>{v.model}</strong>
                    <small>{v.channel_name || "未归属渠道"}</small>
                  </td>
                  <td>
                    <span>输入 {v.prompt_tokens ?? "—"}</span>
                    <small>
                      输出 {v.completion_tokens ?? "—"} · 缓存{" "}
                      {v.cached_prompt_tokens ?? "—"}
                    </small>
                  </td>
                  <td>
                    <strong>收入 ¥{v.revenue}</strong>
                    <small>
                      成本 {v.upstream_cost ?? "—"} · 毛利{" "}
                      {v.gross_margin ?? "—"}
                    </small>
                  </td>
                  <td>
                    <span className={`status-badge status-badge--${v.status}`}>
                      {v.status}
                    </span>
                    <small>{v.is_billed ? "已结算" : "未结算"}</small>
                  </td>
                  <td>
                    <button
                      className="icon-button"
                      aria-label={`查看 ${v.id}`}
                      onClick={() => void open(v.id)}
                    >
                      <ChevronRight />
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : (
        <div className="operation-list">
          {ops.length === 0 && <div className="table-message">暂无待处理异常</div>}
          {ops.map((v) => (
            <article key={v.id}>
              <FileWarning />
              <div>
                <strong>
                  {v.kind === "billing_hold" ? "计费摄取待处理" : "Outbox 死信"}
                </strong>
                <code>{v.reference_id}</code>
                <small>
                  {v.reason_code} · 尝试 {v.attempts} 次
                </small>
              </div>
              <span className="status-badge status-badge--failed">
                {v.status}
              </span>
            </article>
          ))}
        </div>
      )}
      <RequestDetail value={detail} onClose={() => setDetail(null)} />
    </section>
  );
}
function RequestDetail({
  value,
  onClose,
}: {
  value: AdminRequestLog | null;
  onClose: () => void;
}) {
  return (
    <Dialog.Root
      open={value !== null}
      onOpenChange={(o) => {
        if (!o) onClose();
      }}
    >
      <Dialog.Portal>
        <Dialog.Overlay className="dialog-overlay" />
        <Dialog.Content className="dialog-content log-detail">
          <div className="dialog-heading">
            <div>
              <p className="kicker">IMMUTABLE BILLING FACT</p>
              <Dialog.Title>请求费用解释</Dialog.Title>
              <Dialog.Description>
                仅展示已持久化价格快照与脱敏错误，不使用当前价格回算。
              </Dialog.Description>
            </div>
            <Dialog.Close className="icon-button">
              <X />
            </Dialog.Close>
          </div>
          {value && (
            <div className="log-detail-grid">
              {Object.entries({
                "请求 ID": value.id,
                "上游日志": value.newapi_log_id,
                公开模型: value.model,
                上游模型: value.upstream_model || "—",
                渠道: value.channel_name || "—",
                请求类型: value.request_type,
                收入: value.revenue,
                上游成本: value.upstream_cost || "—",
                毛利: value.gross_margin || "—",
                输入快照: value.input_price_snapshot || "—",
                缓存快照: value.cached_input_price_snapshot || "—",
                输出快照: value.output_price_snapshot || "—",
                单位快照: value.unit_price_snapshot || "—",
                错误码: value.error_code || "—",
                脱敏错误: value.error_message || "—",
              }).map(([k, v]) => (
                <div key={k}>
                  <span>{k}</span>
                  <strong>{v}</strong>
                </div>
              ))}
            </div>
          )}
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
