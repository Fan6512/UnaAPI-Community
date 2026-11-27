"use client";

import { UnifiedOnboarding } from "@/components/channels/unified-onboarding";
import {SalesPolicyFields} from "@/components/models/sales-policy-fields";
import type {SalesPolicy} from "@/lib/model-types";

import { adminErrorMessage } from "@/lib/admin-error";

import * as Dialog from "@radix-ui/react-dialog";
import { FormEvent, useCallback, useEffect, useRef, useState } from "react";
import type { ReactNode } from "react";
import { ChevronLeft, ChevronRight, CircleAlert, Clock3, LoaderCircle, PencilLine, Power, RefreshCw, Search, ShieldCheck, X } from "lucide-react";
import { ErrorSummary } from "@/components/error-summary";
import { StepUpDialog } from "@/components/step-up-dialog";
import { clientIdempotencyKey } from "@/lib/client-idempotency";
import { adminPath } from "@/lib/paths";
import type { AdminPricing, AdminPricingPage, AdminPricingRevision, AdminPricingStatus, AdminPricingUnit } from "@/lib/model-types";
import type { AdminRole } from "@/lib/admin-types";

const emptyPage: AdminPricingPage = { items: [], page: 1, page_size: 20, total: 0 };

type PricingDraft = {
	 sales_policy: SalesPolicy | null;
  model: string;
  display_name: string;
  provider: string;
  type: AdminPricing["type"];
  pricing_unit: AdminPricingUnit;
  input_price: string;
  output_price: string;
  unit_price: string;
  cache_hit_ratio: string;
  cost_input_price: string;
  cost_output_price: string;
  cost_unit_price: string;
  cost_cache_hit_ratio: string;
  status: AdminPricingStatus;
  reason: string;
};

type ServingMappingResult = {
  mapping_id: string;
  newapi_channel_id: number | null;
  pushed: boolean;
  error_code?: string;
};

type IngestStatus = { initialized: boolean; watermark?: { id: string }; watermark_age_seconds?: number };

export function pendingServingMappings(mappings: ServingMappingResult[] | undefined) {
  return (mappings ?? []).filter((mapping) => !mapping.pushed);
}

export function servingRetryTarget(payload: { data?: { serving?: boolean } } | null | undefined) {
  return typeof payload?.data?.serving === "boolean" ? payload.data.serving : null;
}

const blankDraft: PricingDraft = {
	 sales_policy: null,
  model: "", display_name: "", provider: "", type: "text", pricing_unit: "per_token",
  input_price: "", output_price: "", unit_price: "", cache_hit_ratio: "1.0000",
  cost_input_price: "", cost_output_price: "", cost_unit_price: "", cost_cache_hit_ratio: "",
  status: "active", reason: "",
};

export function ModelsClient({ role }: { role: AdminRole }) {
  const [quickOpen, setQuickOpen] = useState(false);
  const [data, setData] = useState<AdminPricingPage>(emptyPage);
  const [page, setPage] = useState(1);
  const [search, setSearch] = useState("");
  const [status, setStatus] = useState<"" | AdminPricingStatus>("");
  const [type, setType] = useState<"" | AdminPricing["type"]>("");
  const loadRequest = useRef<AbortController | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [ingestStatus, setIngestStatus] = useState<IngestStatus | null>(null);
  const [ingestError, setIngestError] = useState(false);
  const [editor, setEditor] = useState<AdminPricing | null>(null);
  const [historyModel, setHistoryModel] = useState<AdminPricing | null>(null);
  const [saveNotice, setSaveNotice] = useState<string | null>(null);
  const [servingNotice, setServingNotice] = useState<{ item: AdminPricing; targetServing: boolean; reason: string; idempotencyKey: string; pendingMappings: ServingMappingResult[] } | null>(null);

  const load = useCallback(async () => {
    loadRequest.current?.abort();
    const request = new AbortController();
    loadRequest.current = request;
    setLoading(true);
    setError(null);
    const query = new URLSearchParams({ page_size: type ? "100" : "20" });
    if (search.trim()) query.set("search", search.trim());
    if (status) query.set("status", status);
    async function readPage(sourcePage: number) {
      query.set("page", String(sourcePage));
      const response = await fetch(`${adminPath("/api/models")}?${query}`, { credentials: "same-origin", cache: "no-store", signal: request.signal });
      const payload = await response.json().catch(() => null) as { data?: AdminPricingPage; message?: string } | null;
      if (!response.ok || !payload?.data) throw new Error(adminErrorMessage(response, payload, "模型目录加载失败"));
      return payload.data;
    }
    try {
      if (type) {
        const first = await readPage(1);
        const matching = first.items.filter(item => item.type === type);
        const sourcePages = Math.ceil(first.total / first.page_size);
        for (let sourcePage = 2; sourcePage <= sourcePages; sourcePage++) {
          const next = await readPage(sourcePage);
          matching.push(...next.items.filter(item => item.type === type));
        }
        if (!request.signal.aborted) setData({ items: matching.slice((page - 1) * 20, page * 20), page, page_size: 20, total: matching.length });
      } else {
        const result = await readPage(page);
        if (!request.signal.aborted) setData(result);
      }
    } catch (reason) {
      if (!request.signal.aborted) setError(reason instanceof Error ? reason.message : "模型目录加载失败");
    } finally {
      if (!request.signal.aborted) setLoading(false);
    }
  }, [page, search, status, type]);

  useEffect(() => { void load(); }, [load]);
  useEffect(() => () => loadRequest.current?.abort(), []);
  useEffect(() => {
    fetch(adminPath("/api/billing/ingest-status"), { credentials: "same-origin", cache: "no-store" })
      .then(async (response) => response.ok ? response.json() as Promise<{ data?: IngestStatus }> : null)
      .then((payload) => { if (payload?.data) setIngestStatus(payload.data); else setIngestError(true); })
      .catch(() => setIngestError(true));
  }, []);
  const pages = Math.max(1, Math.ceil(data.total / data.page_size));
  async function toggleServing(item: AdminPricing, retry?: { reason: string; idempotencyKey: string }) {
    const action = (retry ? !item.serving : item.serving) ? "暂停调用" : "恢复调用";
    const billingHint = item.serving ? "暂停后，已有用量仍按原规则计费。" : "";
    const reason = retry?.reason ?? window.prompt(`${billingHint}请输入${action} ${item.display_name} 的原因（至少 3 个字符）`, "")?.trim();
    if (!reason) return;
    if (reason.length < 3) { setError("请填写至少 3 个字符的变更原因"); return; }
    const idempotencyKey = clientIdempotencyKey();
    setError(null);
    setServingNotice(null);
    try {
      const isRetry = Boolean(retry);
      const response = await fetch(adminPath(isRetry ? "/api/models/serving/retry" : `/api/models/${encodeURIComponent(item.model)}/serving`), { method: isRetry ? "POST" : "PATCH", credentials: "same-origin", headers: { "content-type": "application/json", "x-idempotency-key": idempotencyKey }, body: JSON.stringify(isRetry ? { model: item.model, serving: item.serving, original_idempotency_key: retry?.idempotencyKey, reason } : { serving: !item.serving, expected_revision: item.revision, reason }) });
      const payload = await response.json().catch(() => null) as { message?: string; state?: string; mappings?: ServingMappingResult[]; data?: { serving?: boolean } } | null;
      if (!response.ok) throw new Error(payload?.message || `${action}失败`);
      if (response.status === 202 || payload?.state === "partially_applied") {
        const targetServing = servingRetryTarget(payload);
        if (targetServing !== null) {
          setServingNotice({ item: { ...item, serving: targetServing }, targetServing, reason, idempotencyKey, pendingMappings: pendingServingMappings(payload?.mappings) });
        }
      }
      await load();
    } catch (reason) { setError(reason instanceof Error ? reason.message : `${action}失败`); }
  }

  return (
    <section className="model-console" aria-label="模型价格管理">
      <div className="model-toolbar">
        <label className="search-control"><Search aria-hidden="true" /><span className="sr-only">搜索模型</span><input value={search} onChange={(event) => { setSearch(event.target.value); setPage(1); }} placeholder="搜索模型、显示名或服务商" /></label>
        <select aria-label="模型类型" value={type} onChange={(event) => { setType(event.target.value as typeof type); setPage(1); }}>
          <option value="">全部类型</option><option value="text">文本</option><option value="image">图片</option><option value="video">视频</option>
        </select>
        <select aria-label="目录状态" value={status} onChange={(event) => { setStatus(event.target.value as "" | AdminPricingStatus); setPage(1); }}>
          <option value="">全部目录状态</option><option value="active">启用</option><option value="deprecated">停用</option>
        </select>
        <button className="button button--quiet" type="button" onClick={() => void load()} disabled={loading}><RefreshCw className={loading ? "spin" : ""} />刷新</button>
        {role === "admin" && <button className="button button--primary" type="button" onClick={() => setQuickOpen(true)}>＋ 添加模型</button>}
      </div>
      {ingestStatus && !ingestError && (
        <div className="ingest-status">
          <Clock3 aria-hidden="true" />
          <span>计费处理进度：{ingestStatus.initialized ? `已处理至 ${ingestStatus.watermark?.id ?? "位置未知"}${ingestStatus.watermark_age_seconds !== undefined ? `（${Math.floor(ingestStatus.watermark_age_seconds / 60)} 分钟前）` : ""}` : "尚未初始化"}</span>
        </div>
      )}
      {!ingestStatus && !ingestError && <p role="status">正在读取计费处理进度…</p>}
      {ingestError && <div className="ingest-status ingest-status--error"><CircleAlert aria-hidden="true" /><span>计费处理进度读取失败</span></div>}
      <ErrorSummary message={error} />
      {saveNotice && <p role="status">{saveNotice}</p>}
      {servingNotice ? <div className="recovery-panel__notice" role="alert"><ShieldCheck aria-hidden="true" /><div><strong>配置同步中</strong><p>{servingNotice.item.display_name} 已写入{servingNotice.targetServing ? "恢复" : "下架"}意图，待处理映射：{servingNotice.pendingMappings.length}。</p>{servingNotice.pendingMappings.length > 0 ? <ul>{servingNotice.pendingMappings.map((mapping) => <li key={mapping.mapping_id}><code>{mapping.mapping_id}</code>{mapping.newapi_channel_id === null ? " · 尚未分配上游通道" : ` · 上游通道 ${mapping.newapi_channel_id}`}{mapping.error_code ? ` · ${mapping.error_code}` : ""}</li>)}</ul> : null}<button className="button button--quiet" type="button" onClick={() => void toggleServing(servingNotice.item, { reason: servingNotice.reason, idempotencyKey: servingNotice.idempotencyKey })}>重试未生效映射</button></div></div> : null}
      <div className="data-panel">
        <div className="data-panel__meta"><strong>{data.total}</strong><span>个模型 · 第 {data.page}/{pages} 页</span></div>
        <div className="model-table-wrap">
          <table className="model-table">
            <thead><tr><th>模型</th><th>计费</th><th>售价 / 成本 / 毛利</th><th>调用开关</th><th>操作</th></tr></thead>
            <tbody>
              {loading && data.items.length === 0 ? <tr><td colSpan={5}><div className="table-message"><LoaderCircle className="spin" />正在加载模型数据</div></td></tr> : null}
              {!loading && data.items.length === 0 ? <tr><td colSpan={5}><div className="table-message">没有符合条件的模型。</div></td></tr> : null}
              {data.items.map((item) => <ModelRow key={item.id} item={item} role={role} onEdit={() => setEditor(item)} onHistory={() => setHistoryModel(item)} onToggleServing={() => void toggleServing(item)} />)}
            </tbody>
          </table>
        </div>
        <div className="table-pagination">
          <button className="icon-button" aria-label="上一页" disabled={page <= 1 || loading} onClick={() => setPage((value) => Math.max(1, value - 1))}><ChevronLeft /></button>
          <span>第 {page} 页 / 共 {pages} 页</span>
          <button className="icon-button" aria-label="下一页" disabled={page >= pages || loading} onClick={() => setPage((value) => value + 1)}><ChevronRight /></button>
        </div>
      </div>
      <PricingEditor role={role} open={editor !== null} target={editor} onOpenChange={(open) => { if (!open) setEditor(null); }} onSaved={(notice) => { setSaveNotice(notice); setEditor(null); void load(); }} />
      <RevisionDialog target={historyModel} onOpenChange={(open) => { if (!open) setHistoryModel(null); }} />
      {quickOpen && <UnifiedOnboarding open modelOnly onOpenChange={setQuickOpen} onSaved={() => void load()} />}
    </section>
  );
}

function ModelRow({ item, role, onEdit, onHistory, onToggleServing }: { item: AdminPricing; role: AdminRole; onEdit: () => void; onHistory: () => void; onToggleServing: () => void }) {
  const price = item.pricing_unit === "per_token"
    ? <><PriceLine label="输入" selling={item.input_price} cost={item.cost_input_price} margin={item.input_margin} /><PriceLine label="输出" selling={item.output_price} cost={item.cost_output_price} margin={item.output_margin} /></>
    : <PriceLine label="单位" selling={item.unit_price} cost={item.cost_unit_price} margin={item.unit_margin} />;
  return <tr>
    <td><div className="model-identity"><strong>{item.display_name}</strong><code>{item.model}</code><span>{item.provider} · {typeLabel(item.type)}</span></div></td>
    <td><span className="unit-badge">{unitLabel(item.pricing_unit)}</span></td>
    <td><div className="price-stack">{price}</div></td>
    <td>
      <span className={`status-badge status-badge--${item.serving ? "active" : "disabled"}`}>{item.serving ? "已开启" : "已暂停"}</span>
      {item.status !== "active" && <p>目录已停用</p>}
      {item.v1_status !== "enabled" && item.status === "active" && <p>{v1Label(item.v1_status)}</p>}
    </td>
    <td><div className="row-actions">{role === "admin" && <><button className="button button--text" type="button" onClick={onEdit}><PencilLine />设置价格</button><button className="button button--text" type="button" onClick={onToggleServing}><Power />{item.serving ? "暂停调用" : "恢复调用"}</button></>}<button className="button button--text" type="button" onClick={onHistory}>查看详情</button></div></td>
  </tr>;
}

function PriceLine({ label, selling, cost, margin }: { label: string; selling: string | null; cost: string | null; margin: string | null }) {
  return <div><span>{label}</span><code>售 {selling ?? "—"}</code><code>成本 {cost ?? "未知"}</code><code className={margin === null || margin === undefined ? undefined : margin.startsWith("-") ? "negative" : "positive"}>毛利 {margin ?? "—"}</code></div>;
}

export function PricingEditor({ open, target, onOpenChange, onSaved }: { role: AdminRole; open: boolean; target: AdminPricing | null; onOpenChange: (open: boolean) => void; onSaved: (notice: string) => void }) {
  const [draft, setDraft] = useState<PricingDraft>(blankDraft);
  const [verified, setVerified] = useState(false);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const originalRequest = useRef<{ body: string; key: string } | null>(null);
  const [syncNotice, setSyncNotice] = useState<string | null>(null);
  useEffect(() => {
    if (!open) return;
    if (target) setDraft(draftFromPricing(target));
    setVerified(false); setError(null); setSyncNotice(null); originalRequest.current = null;
  }, [open, target]);
  const editing = target;

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!verified || !editing) { setError("请先选择模型并完成动态口令验证"); return; }
    if (draft.reason.trim().length < 3) { setError("请填写至少 3 个字符的变更原因"); return; }
    setPending(true); setError(null);
    const tokenPricing = draft.pricing_unit === "per_token";
    const body = {
      sales_policy: draft.type === "text" ? draft.sales_policy : null,
      display_name: draft.display_name.trim(), provider: draft.provider.trim(), type: draft.type, pricing_unit: draft.pricing_unit,
      input_price: tokenPricing ? nullable(draft.input_price) : null,
      output_price: tokenPricing ? nullable(draft.output_price) : null,
      unit_price: tokenPricing ? null : nullable(draft.unit_price),
      cache_hit_ratio: draft.cache_hit_ratio.trim(),
      cost_input_price: tokenPricing ? nullable(draft.cost_input_price) : null,
      cost_output_price: tokenPricing ? nullable(draft.cost_output_price) : null,
      cost_unit_price: tokenPricing ? null : nullable(draft.cost_unit_price),
      cost_cache_hit_ratio: nullable(draft.cost_cache_hit_ratio), status: draft.status, reason: draft.reason.trim(),
      expected_revision: editing.revision,
    };
    const requestBody = JSON.stringify(body);
    if (!originalRequest.current || originalRequest.current.body !== requestBody) {
      originalRequest.current = { body: requestBody, key: clientIdempotencyKey() };
      setSyncNotice(null);
    }
    let clearVerification = false;
    try {
      const url = adminPath(`/api/models/${encodeURIComponent(editing.model)}`);
      const response = await fetch(url, { method: "PATCH", credentials: "same-origin", headers: { "content-type": "application/json", "x-idempotency-key": originalRequest.current.key }, body: originalRequest.current.body });
      const payload = await response.json().catch(() => null) as { code?: string; message?: string; state?: string; data?: { configuration_state?: string } } | null;
      if (!response.ok) {
        clearVerification = requiresReauthentication(response.status, payload?.code);
        throw new Error(adminErrorMessage(response, payload, "模型保存失败"));
      }
      if (!payload?.data) throw new Error("保存结果未知；请刷新模型和映射状态，勿重复创建。");
      if (response.status === 202 || payload.state === "partially_applied") {
        setSyncNotice("原修订仍在同步；继续同步会重放原请求与预期修订。修改表单会发起新命令。");
        return;
      }
      originalRequest.current = null;
      onSaved("价格修订已保存。");
    } catch (reason) {
      if (clearVerification) setVerified(false);
      setError(reason instanceof Error ? reason.message : "模型保存失败");
    } finally { setPending(false); }
  }

  return <Dialog.Root open={open && target !== null} onOpenChange={onOpenChange}><Dialog.Portal><Dialog.Overlay className="dialog-overlay" /><Dialog.Content className="dialog-content model-editor" aria-describedby="model-editor-description">
    <div className="dialog-heading"><div><Dialog.Title>{`${editing?.display_name ?? "模型"} · 价格设置`}</Dialog.Title><Dialog.Description id="model-editor-description">修改对外售价与采购成本；缓存倍率与闲时策略在高级设置。</Dialog.Description></div><Dialog.Close className="icon-button" aria-label="关闭"><X /></Dialog.Close></div>
    <form className="pricing-form" onSubmit={submit}>
      <ErrorSummary message={error} />
      {syncNotice && <p role="status">{syncNotice}</p>}
      <dl className="model-readonly">
        <dt>模型名称</dt><dd><strong>{editing?.display_name}</strong></dd>
        <dt>类型</dt><dd>{editing?.type ? typeLabel(editing.type) : "—"}</dd>
        <dt>计费单位</dt><dd>{editing?.pricing_unit ? unitLabel(editing.pricing_unit) : "—"}</dd>
        <dt>当前生效</dt><dd>{editing?.effective_revision ? `R${editing.effective_revision}` : "待确认"}</dd>
        <dt>同步状态</dt><dd>{priceSyncLabel(editing?.configuration_state)}</dd>
      </dl>
      <p className="form-hint">售价、成本和预计毛利单位为{unitLabel(draft.pricing_unit)}。成本未知时不计算毛利。确认免费时可填写 0。</p>
      {draft.pricing_unit === "per_token" ? <div className="form-grid form-grid--prices">
        <DecimalField label="输入售价" value={draft.input_price} onChange={(value) => setDraft({ ...draft, input_price: value })} required />
        <DecimalField label="输入成本" value={draft.cost_input_price} onChange={(value) => setDraft({ ...draft, cost_input_price: value })}  />
        <MarginPreview label="输入" price={draft.input_price} cost={draft.cost_input_price} unit={draft.pricing_unit} />
        <DecimalField label="输出售价" value={draft.output_price} onChange={(value) => setDraft({ ...draft, output_price: value })} required />
        <DecimalField label="输出成本" value={draft.cost_output_price} onChange={(value) => setDraft({ ...draft, cost_output_price: value })}  />
        <MarginPreview label="输出" price={draft.output_price} cost={draft.cost_output_price} unit={draft.pricing_unit} />
      </div> : <div className="form-grid">
        <DecimalField label="单位售价" value={draft.unit_price} onChange={(value) => setDraft({ ...draft, unit_price: value })} required />
        <DecimalField label="单位成本" value={draft.cost_unit_price} onChange={(value) => setDraft({ ...draft, cost_unit_price: value })}  />
        <MarginPreview label="单位" price={draft.unit_price} cost={draft.cost_unit_price} unit={draft.pricing_unit} />
      </div>}
      <details className="pricing-fieldset"><summary>高级：闲时折扣、缓存倍率和名称</summary>
      {draft.type === "text" && <SalesPolicyFields value={draft.sales_policy} onChange={sales_policy=>setDraft({...draft,sales_policy})} kind={draft.type} inputPrice={draft.input_price} outputPrice={draft.output_price} cacheHitRatio={draft.cache_hit_ratio} unitPrice={draft.unit_price}/>}
      <div className="form-grid"><Field label="缓存售价倍率"><input value={draft.cache_hit_ratio} onChange={(event) => setDraft({ ...draft, cache_hit_ratio: event.target.value })} inputMode="decimal" required /></Field><Field label="缓存成本倍率"><input value={draft.cost_cache_hit_ratio} onChange={(event) => setDraft({ ...draft, cost_cache_hit_ratio: event.target.value })} inputMode="decimal" placeholder="可选" /></Field></div>
      <div className="form-grid"><Field label="显示名称"><input value={draft.display_name} onChange={(event) => setDraft({ ...draft, display_name: event.target.value })} required maxLength={100} /></Field><Field label="服务商"><input value={draft.provider} onChange={(event) => setDraft({ ...draft, provider: event.target.value })} required maxLength={50} /></Field></div>
      </details>
      <Field label="变更原因"><textarea value={draft.reason} onChange={(event) => setDraft({ ...draft, reason: event.target.value })} minLength={3} maxLength={500} required placeholder="说明为什么需要本次价格或状态变更" /></Field>
      <div className="editor-security"><div><ShieldCheck /><span>{verified ? "管理员身份验证已完成" : "写操作需要管理员身份验证（6 位动态验证码）"}</span></div><StepUpDialog triggerLabel={verified ? "重新验证" : "验证写入权限"} onVerified={() => { setVerified(true); setError(null); }} /></div>
      <div className="button-row"><Dialog.Close className="button button--quiet" type="button">取消</Dialog.Close><button className="button button--primary" type="submit" disabled={pending || !verified}>{pending ? <LoaderCircle className="spin" /> : <ShieldCheck />}{syncNotice ? "继续同步原修订" : "保存模型价格"}</button></div>
    </form>
  </Dialog.Content></Dialog.Portal></Dialog.Root>;
}

function RevisionDialog({ target, onOpenChange }: { target: AdminPricing | null; onOpenChange: (open: boolean) => void }) {
  const [items, setItems] = useState<AdminPricingRevision[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  useEffect(() => {
    if (!target) return;
    let cancelled = false;
    setItems([]); setLoading(true); setError(null);
    fetch(adminPath(`/api/models/${encodeURIComponent(target.model)}/revisions?limit=50`), { credentials: "same-origin", cache: "no-store" })
      .then(async (response) => { const payload = await response.json() as { data?: AdminPricingRevision[]; message?: string }; if (!response.ok || !payload.data) throw new Error(payload.message || "修订历史加载失败"); if (!cancelled) setItems(payload.data); })
      .catch((reason) => { if (!cancelled) setError(reason instanceof Error ? reason.message : "修订历史加载失败"); })
      .finally(() => { if (!cancelled) setLoading(false); });
    return () => { cancelled = true; };
  }, [target]);
  return <Dialog.Root open={target !== null} onOpenChange={onOpenChange}><Dialog.Portal><Dialog.Overlay className="dialog-overlay" /><Dialog.Content className="dialog-content revision-dialog" aria-describedby="revision-description"><div className="dialog-heading"><div><Dialog.Title>{target?.display_name} · 模型详情</Dialog.Title><Dialog.Description id="revision-description">查看调用开关、价格同步状态和历史变更。</Dialog.Description></div><Dialog.Close className="icon-button" aria-label="关闭"><X /></Dialog.Close></div>
    {target && <dl className="model-readonly">
      <dt>目录状态</dt><dd>{target.status === "active" ? "启用" : "停用"}</dd>
      <dt>发布状态</dt><dd>{v1Label(target.v1_status)}</dd>
      <dt>调用开关</dt><dd>{target.serving ? "已开启" : "已暂停"}</dd>
      <dt>当前生效</dt><dd>{target.effective_revision ? `R${target.effective_revision}` : "待确认"}</dd>
      <dt>最新修订</dt><dd>R{target.revision}</dd>
      <dt>同步状态</dt><dd>{priceSyncLabel(target.configuration_state)}</dd>
    </dl>}
    <h3>变更历史</h3>
    <ErrorSummary message={error} />{loading ? <div className="table-message"><LoaderCircle className="spin" />加载历史</div> : <div className="revision-list">{items.map((item) => <article key={item.id}><header><strong>R{item.revision}</strong><time>{formatTime(item.created_at)}</time></header><p>{item.reason}</p><div><code>{item.snapshot?.pricing_unit === "per_token" ? `输入 ${item.snapshot.input_price ?? "—"} / 输出 ${item.snapshot.output_price ?? "—"}` : `单位 ${item.snapshot?.unit_price ?? "—"}`}</code><span className={`status-badge status-badge--${item.snapshot?.status}`}>{item.snapshot?.status === "active" ? "启用" : "停用"}</span></div></article>)}</div>}</Dialog.Content></Dialog.Portal></Dialog.Root>;
}

function Field({ label, children }: { label: string; children: ReactNode }) { return <label className="field"><span>{label}</span>{children}</label>; }
function DecimalField({ label, value, onChange, required = false }: { label: string; value: string; onChange: (value: string) => void; required?: boolean }) { return <Field label={label}><input value={value} onChange={(event) => onChange(event.target.value)} inputMode="decimal" placeholder="0.000000" pattern="\d{1,4}(\.\d{1,6})?" required={required} /></Field>; }
function nullable(value: string) { const trimmed = value.trim(); return trimmed || null; }
function requiresReauthentication(status: number, code?: string) { return status === 401 || status === 403 || code === "STEP_UP_REQUIRED" || code === "ASSURANCE_REQUIRED" || code === "STEP_UP_EXPIRED"; }
function draftFromPricing(value: AdminPricing): PricingDraft { return { ...blankDraft, sales_policy:value.sales_policy??null, model: value.model, display_name: value.display_name, provider: value.provider, type: value.type, pricing_unit: value.pricing_unit, input_price: value.input_price ?? "", output_price: value.output_price ?? "", unit_price: value.unit_price ?? "", cache_hit_ratio: value.cache_hit_ratio, cost_input_price: value.cost_input_price ?? "", cost_output_price: value.cost_output_price ?? "", cost_unit_price: value.cost_unit_price ?? "", cost_cache_hit_ratio: value.cost_cache_hit_ratio ?? "", status: value.status }; }
function typeLabel(value: AdminPricing["type"]) { return ({ text: "文本", image: "图片", video: "视频", embedding: "向量", audio: "音频", rerank: "重排", moderation: "审核" } as const)[value]; }
function v1Label(value: AdminPricing["v1_status"]) {
  return { candidate: "待发布", enabled: "已发布", unsupported: "暂不支持", blocked_by_poc: "验证未通过" }[value] ?? "待确认";
}
function unitLabel(value: AdminPricingUnit) {
  return { per_token: "人民币元 / 百万 Token", per_image: "人民币元 / 张", per_second: "人民币元 / 秒", per_request: "人民币元 / 次" }[value];
}
function MarginPreview({ label, price, cost, unit }: { label: string; price: string; cost: string; unit: AdminPricingUnit }) {
  const decimal = /^\d{1,4}(?:\.\d{1,6})?$/;
  const margin = decimal.test(price) && decimal.test(cost)
    ? (Math.round(Number(price) * 1_000_000) - Math.round(Number(cost) * 1_000_000)) / 1_000_000
    : null;
  return <p className="margin-display">{label}预计毛利：{margin === null
    ? cost === "" ? "成本未知" : "待填写有效售价和成本"
    : `${margin.toFixed(6)} ${unitLabel(unit)}`}</p>;
}
function priceSyncLabel(state?: string) { return ({ pausing: "暂停接单中", configuring: "配置同步中", resuming: "恢复接单中", applied: "已同步", succeeded: "已同步", partially_applied: "配置同步中", failed: "同步失败", pending: "等待同步", configured_pending_sync: "配置同步中" } as Record<string,string>)[state ?? ""] ?? "同步待确认"; }
function formatTime(value: string) { return new Intl.DateTimeFormat("zh-CN", { month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", hour12: false }).format(new Date(value)); }
