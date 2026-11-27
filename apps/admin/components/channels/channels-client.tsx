"use client";

import { adminErrorMessage } from "@/lib/admin-error";

import type { ComponentProps } from "react";
import { Fragment, useCallback, useEffect, useState } from "react";
import {
  ChevronLeft,
  ChevronRight,
  LoaderCircle,
  RefreshCw,
  Search,
} from "lucide-react";
import { UnifiedOnboarding } from "@/components/channels/unified-onboarding";
import { ChannelEditor } from "@/components/channels/channel-editor";
import { ChannelRow } from "@/components/channels/channel-row";
import { CredentialEditor } from "@/components/channels/credential-editor";
import { MappingsDialog } from "@/components/channels/mappings-dialog";
import { ErrorSummary } from "@/components/error-summary";
import type { AdminRole } from "@/lib/admin-types";
import type {
  AdminChannel,
  AdminChannelPage,
  ChannelStatus,
} from "@/lib/channel-types";
import { adminPath } from "@/lib/paths";

const emptyPage: AdminChannelPage = {
  items: [],
  page: 1,
  page_size: 20,
  total: 0,
};
const checkFailureLabels = new Map([
  ["CHANNEL_CONNECTION_FAILED", "检查失败"],
  ["CHANNEL_MODEL_DISCOVERY_DENIED", "需检查 Key 权限"],
  ["CHANNEL_MODEL_DISCOVERY_UNAVAILABLE", "模型列表不可用"],
  ["CHANNEL_MODEL_DISCOVERY_INVALID_RESPONSE", "上游响应异常"],
  ["CHANNEL_CREDENTIAL_UNAVAILABLE", "需配置 API Key"],
]);
export function ChannelsClient({ role }: { role: AdminRole }) {
  const [data, setData] = useState<AdminChannelPage>(emptyPage);
  const [batchOpen, setBatchOpen] = useState(false);
  const [page, setPage] = useState(1);
  const [search, setSearch] = useState("");
  const [status, setStatus] = useState<"" | ChannelStatus>("");
  const [grouped, setGrouped] = useState(true);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [saveNotice, setSaveNotice] = useState<string | null>(null);
  const [editor, setEditor] = useState<AdminChannel | null>(null);
  const [credential, setCredential] = useState<AdminChannel | null>(null);
  const [mappingChannel, setMappingChannel] = useState<AdminChannel | null>(
    null,
  );
  const [testing, setTesting] = useState<string | null>(null);
  const [testResult, setTestResult] = useState<Record<string, ComponentProps<typeof ChannelRow>["check"]>>({});
  const [checkFilter, setCheckFilter] = useState("");
  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    const query = new URLSearchParams({ page: String(page), page_size: "20" });
    if (search.trim()) query.set("search", search.trim());
    if (status) query.set("status", status);
    try {
      const response = await fetch(`${adminPath("/api/channels")}?${query}`, {
        credentials: "same-origin",
        cache: "no-store",
      });
      const payload = (await response.json().catch(() => null)) as {
        data?: AdminChannelPage;
        message?: string;
      } | null;
      if (!response.ok || !payload?.data)
        throw new Error(adminErrorMessage(response, payload, "渠道列表加载失败"));
      setData(payload.data);
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : "渠道列表加载失败");
    } finally {
      setLoading(false);
    }
  }, [page, search, status]);
  useEffect(() => {
    void load();
  }, [load]);
  const pages = Math.max(1, Math.ceil(data.total / data.page_size));
  const visibleItems = data.items.filter(item => {
    if (checkFilter === "") return true;
    const check = testResult[item.id];
    return checkFilter === "unchecked" ? !check : check?.passed === (checkFilter === "passed");
  });
  const channelGroups = grouped
    ? Array.from(new Set(visibleItems.map(item => item.provider))).map(provider => ({ provider, items: visibleItems.filter(item => item.provider === provider) }))
    : [{ provider: "", items: visibleItems }];
  async function testChannel(channel: AdminChannel) {
    if (testing !== null) return;
    setTesting(channel.id);
    setError(null);
    try {
      const response = await fetch(
        adminPath(`/api/channels/${channel.id}/test`),
        { method: "POST", credentials: "same-origin" },
      );
      const payload = (await response.json().catch(() => null)) as {
        data?: { status_code: number; latency_ms: number };
        code?: string;
        message?: string;
      } | null;
      if (!response.ok || !payload?.data) {
        const label = checkFailureLabels.get(payload?.code ?? "");
        if (label) {
          setTestResult(value => ({ ...value, [channel.id]: {
            passed: false, at: new Date().toISOString(), label,
          } }));
        }
        throw new Error(adminErrorMessage(response, payload, "未取得连接检查结果"));
      }
      const { status_code, latency_ms } = payload.data;
      setTestResult(value => ({ ...value, [channel.id]: {
        passed: true, at: new Date().toISOString(), label: `检查通过（HTTP ${status_code} · ${latency_ms} ms）`,
      } }));
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : "未取得连接检查结果");
    } finally {
      setTesting(null);
    }
  }
  return (
    <section className="channel-console" aria-label="渠道管理">
      <div className="model-toolbar channel-toolbar">
        <label className="search-control">
          <Search aria-hidden="true" />
          <span className="sr-only">搜索渠道</span>
          <input
            value={search}
            onChange={(event) => {
              setSearch(event.target.value);
              setPage(1);
            }}
            placeholder="搜索渠道、供应商"
          />
        </label>
        <select
          aria-label="渠道状态"
          value={status}
          onChange={(event) => {
            setStatus(event.target.value as "" | ChannelStatus);
            setPage(1);
          }}
        >
          <option value="">全部状态</option>
          <option value="active">已启用</option>
          <option value="disabled">已停用</option>
        </select>
        <select aria-label="本页连接检查结果" value={checkFilter} onChange={event => setCheckFilter(event.target.value)}>
          <option value="">本页全部检查结果</option>
          <option value="passed">检查通过</option>
          <option value="failed">检查结果需处理</option>
          <option value="unchecked">尚未检查</option>
        </select>
        <button
          className="button button--quiet"
          type="button"
          onClick={() => void load()}
          disabled={loading}
        >
          <RefreshCw className={loading ? "spin" : ""} />
          刷新
        </button>
        {role === "admin" && <button type="button" className="button button--primary" onClick={() => setBatchOpen(true)}>＋ 添加渠道</button>}
      </div>
      <label className="checkbox-field"><input type="checkbox" checked={grouped} onChange={event => setGrouped(event.target.checked)} />按服务商分组</label>
      <ErrorSummary message={error} />
      {saveNotice && <p role="status">{saveNotice}</p>}
      <div className="data-panel">
        <div className="data-panel__meta">
          <strong>{data.total}</strong>
          <span>
            个渠道 · 第 {data.page}/{pages} 页
          </span>
        </div>
        <div className="model-table-wrap">
          <table className="model-table channel-table">
            <thead>
              <tr>
                <th>渠道名称</th>
                <th>连接检查</th>
                <th>关联模型</th>
                <th>启用状态</th>
                <th>操作</th>
              </tr>
            </thead>
            <tbody>
              {loading ? (
                <tr>
                  <td colSpan={5}>
                    <div className="table-message">
                      <LoaderCircle className="spin" />
                      加载渠道
                    </div>
                  </td>
                </tr>
              ) : visibleItems.length === 0 ? (
                <tr>
                  <td colSpan={5}>
                    <div className="table-message">没有符合条件的渠道</div>
                  </td>
                </tr>
              ) : (
                channelGroups.map(group => <Fragment key={group.provider}>
                  {grouped && <tr><th colSpan={5} scope="rowgroup">{group.provider || "未设置服务商"} · {group.items.length} 个渠道</th></tr>}
                  {group.items.map((item) => (
                  <ChannelRow
                    key={item.id}
                    item={item}
                    role={role}
                    check={testResult[item.id]}
                    testing={testing === item.id}
                    onTest={() => void testChannel(item)}
                    onEdit={() => setEditor(item)}
                    onCredential={() => setCredential(item)}
                    onMappings={() => setMappingChannel(item)}
                  />
                  ))}
                </Fragment>)
              )}
            </tbody>
          </table>
        </div>
      </div>
      <div className="pagination">
        <button
          className="button button--quiet"
          disabled={page <= 1 || loading}
          onClick={() => setPage((value) => value - 1)}
        >
          <ChevronLeft />
          上一页
        </button>
        <span>
          {page} / {pages}
        </span>
        <button
          className="button button--quiet"
          disabled={page >= pages || loading}
          onClick={() => setPage((value) => value + 1)}
        >
          下一页
          <ChevronRight />
        </button>
      </div>
      {role === "admin" && <UnifiedOnboarding open={batchOpen} channelOnly onOpenChange={setBatchOpen} onSaved={(notice) => { setSaveNotice(notice ?? "渠道已保存"); void load(); }} />}
      <ChannelEditor
        target={editor}
        onOpenChange={(open) => {
          if (!open) setEditor(null);
        }}
        onSaved={() => {
          if (editor) setTestResult(value => ({ ...value, [editor.id]: undefined }));
          setEditor(null);
          void load();
        }}
      />
      <CredentialEditor
        target={credential}
        onOpenChange={(open) => {
          if (!open) setCredential(null);
        }}
        onSaved={() => {
          if (credential) setTestResult(value => ({ ...value, [credential.id]: undefined }));
          setCredential(null);
          void load();
        }}
      />
      <MappingsDialog
        target={mappingChannel}
        role={role}
        onOpenChange={(open) => {
          if (!open) setMappingChannel(null);
        }}
        onChanged={() => void load()}
      />
    </section>
  );
}
