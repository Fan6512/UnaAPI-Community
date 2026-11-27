"use client";

import * as Dialog from "@radix-ui/react-dialog";
import { useEffect, useRef, useState } from "react";
import { DialogHeading, Field, Security } from "@/components/channels/editor-parts";
import { ChannelConnectionForm } from "@/components/channels/channel-connection-form";
import { ErrorSummary } from "@/components/error-summary";
import { adminErrorMessage } from "@/lib/admin-error";
import { clientIdempotencyKey } from "@/lib/client-idempotency";
import { adminPath } from "@/lib/paths";
import { batchChannelsSchema, createChannelMappingSchema, createModelPricingSchema } from "@/lib/schemas";
import { exactCostRatio } from "@/lib/onboarding-cost";
import { imageCapabilitiesSchema, type ImageCapabilities } from "@/lib/image-capabilities";
import { onboardingEvidenceSchema, onboardingPricingEnvelopeSchema, imageOnboardingEvidenceSchema } from "@/lib/onboarding-evidence";
import type { AdminChannel, ChannelMapping } from "@/lib/channel-types";
import type { AdminPricing } from "@/lib/model-types";
import type {SalesPolicy} from "@/lib/model-types";
import {SalesPolicyFields} from "@/components/models/sales-policy-fields";

type Account = Pick<AdminChannel, "id" | "name" | "provider" | "default_priority" | "default_weight">;
type Preview = { preview_hash: string; items: Record<string, unknown>[] };
type Operation = { id: string; model: string; path: string; body: Record<string, unknown>; key: string; frozen: boolean; attempted?: boolean; state?: string; rejected?: boolean; mapping?: ChannelMapping; serving?: boolean };
type Batch = { path: string; key: string; body: Record<string, unknown>; preview: Preview; operations?: Operation[] };
type Draft = { costInput: string; costOutput: string; source: string; compatible: boolean };
const emptyDraft: Draft = { costInput: "", costOutput: "", source: "", compatible: false };
const safeChannelFailures = ["VALIDATION_ERROR", "CHANNEL_TARGET_FORBIDDEN", "CHANNEL_CONFLICT", "CHANNEL_NOT_FOUND", "CHANNEL_LEGACY_READ_ONLY"];
type ImageDraft = Pick<Draft, "costInput" | "source" | "compatible"> & {
  profile: ImageCapabilities["request_profile"] | "";
  sizeMode: ImageCapabilities["size_mode"] | "";
  defaultSize: string;
  sizes: string;
  dimensions: Record<keyof NonNullable<ImageCapabilities["custom_size"]>, string>;
  qualities: string;
  styles: string;
  formats: string;
  watermark: boolean;
  capabilitySource: string;
  capabilityConfirmed: boolean;
  allSizes: boolean;
  contractSource: string;
  contractVersion: string;
  effective: string;
};
const emptyImageDraft: ImageDraft = {
  costInput: "", source: "", compatible: false,
  profile: "", sizeMode: "", defaultSize: "", sizes: "",
  dimensions: { min_width: "", max_width: "", min_height: "", max_height: "", step: "" },
  qualities: "", styles: "", formats: "", watermark: false, capabilitySource: "", capabilityConfirmed: false,
  allSizes: false, contractSource: "", contractVersion: "", effective: "",
};
const imageDraftKey = (channel: string, model: string, upstream: string) => JSON.stringify([channel, model, upstream]);
const imageOptions = (value: string) => value.split(/[,，\n]/).map(item => item.trim()).filter(Boolean);

function ImageModelFields({ label, draft, onChange }: { label: string; draft: ImageDraft; onChange: (patch: Partial<ImageDraft>) => void }) {
  function changeCapabilities(patch: Partial<ImageDraft>) {
    onChange({ capabilityConfirmed: false, allSizes: false, ...patch });
  }
  function changeContract(patch: Partial<ImageDraft>) {
    onChange(patch);
  }
  return <>
    <Field label={label + " 采购成本（人民币元 / 张）"}><input inputMode="decimal" value={draft.costInput} onChange={event => changeContract({ costInput: event.target.value, allSizes: false })} /></Field>
    <Field label={label + " 账户采购资料来源"}><input value={draft.source} onChange={event => changeContract({ source: event.target.value, allSizes: false })} /></Field>
    <label className="checkbox-field"><input type="checkbox" checked={draft.compatible} onChange={event => changeContract({ compatible: event.target.checked })} />已确认该独立账号的模型、协议和采购口径</label>
    <Field label="请求协议"><select value={draft.profile} onChange={event => {
      const profile = event.target.value as ImageDraft["profile"];
      const chat = profile === "openai_chat_images";
      changeCapabilities({ profile, compatible: false, ...(chat ? {
        sizeMode: "provider_default", defaultSize: "", sizes: "", dimensions: emptyImageDraft.dimensions,
        qualities: "", styles: "", formats: "", watermark: false,
      } : {}) });
    }}>
      <option value="">请选择协议</option>
      <option value="openai_images">OpenAI Images 生图</option>
      <option value="openai_chat_images">OpenAI Chat 生图</option>
      <option value="ark_images">Ark</option>
      <option value="siliconflow_images">SiliconFlow</option>
    </select></Field>
    <Field label="尺寸规则"><select disabled={draft.profile === "openai_chat_images"} value={draft.sizeMode} onChange={event => changeCapabilities({ sizeMode: event.target.value as ImageDraft["sizeMode"], defaultSize: "", sizes: "", dimensions: emptyImageDraft.dimensions })}>
      <option value="">请选择尺寸规则</option>
      <option value="provider_default">供应商默认</option>
      <option value="choices">可选像素尺寸</option>
      <option value="tiers">分辨率档位</option>
      <option value="custom_range">自定义宽高范围</option>
    </select></Field>
    {draft.profile !== "openai_chat_images" && draft.sizeMode && <Field label="默认尺寸"><input value={draft.defaultSize} onChange={event => changeCapabilities({ defaultSize: event.target.value })} placeholder="未声明时留空" /></Field>}
    {(draft.sizeMode === "choices" || draft.sizeMode === "tiers") && <Field label={draft.sizeMode === "tiers" ? "允许档位" : "允许尺寸"}><input value={draft.sizes} onChange={event => changeCapabilities({ sizes: event.target.value })} placeholder={draft.sizeMode === "tiers" ? "2K, 4K" : "1024x1024, 1024x1536"} /></Field>}
    {draft.sizeMode === "custom_range" && <div className="form-grid">{([
      ["min_width", "最小宽度"], ["max_width", "最大宽度"], ["min_height", "最小高度"], ["max_height", "最大高度"], ["step", "尺寸步长"],
    ] as const).map(([field, name]) => <Field key={field} label={name}><input inputMode="numeric" value={draft.dimensions[field]} onChange={event => changeCapabilities({ dimensions: { ...draft.dimensions, [field]: event.target.value } })} /></Field>)}</div>}
    <Field label="供应商能力规则来源（勿含密钥）"><input value={draft.capabilitySource} onChange={event => changeCapabilities({ capabilitySource: event.target.value })} /></Field>
    <label className="checkbox-field"><input type="checkbox" checked={draft.capabilityConfirmed} onChange={event => changeCapabilities({ capabilityConfirmed: event.target.checked })} />已核对模型能力资料</label>
    {draft.profile === "openai_chat_images" && <p>仅供应商默认尺寸，单图、非流式。先保存候选，再从渠道模型映射列表进入「审核图片合同」；适配器发布证据由服务端校验。</p>}
    {draft.profile !== "openai_chat_images" && <details><summary>高级：质量、画风、格式与水印</summary>
      {([["qualities", "质量选项"], ["styles", "画风选项"], ["formats", "输出格式"]] as const).map(([field, name]) =>
        <Field key={field} label={name}><input value={draft[field]} onChange={event => changeCapabilities({ [field]: event.target.value })} placeholder={field === "formats" ? "png, jpeg, webp" : "逗号分隔"} /></Field>)}
      <label className="checkbox-field"><input type="checkbox" checked={draft.watermark} onChange={event => changeCapabilities({ watermark: event.target.checked })} />供应商支持水印选项</label>
    </details>}
    <details><summary>高级：此模型的渠道收费合同</summary>
      <Field label="收费规则来源（勿含密钥）"><input value={draft.contractSource} onChange={event => changeContract({ contractSource: event.target.value, allSizes: false })} /></Field>
      <Field label="合同版本"><input value={draft.contractVersion} onChange={event => changeContract({ contractVersion: event.target.value, allSizes: false })} /></Field>
      <Field label="合同生效时间"><input type="datetime-local" value={draft.effective} onChange={event => changeContract({ effective: event.target.value, allSizes: false })} /></Field>
      <label className="checkbox-field"><input type="checkbox" checked={draft.allSizes} onChange={event => changeContract({ allSizes: event.target.checked })} />已确认此模型在该渠道的所有允许尺寸与质量按同一单张价采购</label>
      <p>零输出及不确定费用保留待核对；合同须通过独立的「审核图片合同」操作确认。本表单仅保存候选，不会启用 Serving。</p>
    </details>
  </>;
}

export function parseAccountLines(value: string) {
  const lines = value.split(/\r?\n/).map(line => line.trim()).filter(Boolean);
  if (!lines.length || lines.length > 100) throw new Error("每批需要 1–100 个账号");
  const seen = new Set<string>();
  return lines.map((line, index) => {
    const parts = line.split("|").map(part => part.trim());
    if (parts.length !== 2 || !parts[0] || !parts[1] || seen.has(parts[0].toLowerCase())) throw new Error("每行填写唯一账号别名 | Key");
    seen.add(parts[0].toLowerCase());
    return { item_id: `account-${index + 1}`, name: parts[0], credential: parts[1] };
  });
}
export function parseSingleAccount(name: string, credential: string) {
  const channelName = name.trim();
  const key = credential.trim();
  if (!channelName || !key) throw new Error("请填写渠道名称和 API Key");
  if (/[\r\n]/.test(channelName) || /[\r\n]/.test(key)) throw new Error("单渠道名称和 Key 不能包含换行");
  return [{ item_id: "account-1", name: channelName, credential: key }];
}
export function parseModelLines(value: string) {
  const seen = new Set<string>();
  return value.split(/\r?\n/).map(line => line.trim()).filter(Boolean).map(line => {
    const parts = line.split("|").map(part => part.trim());
    const upstream = parts[0], model = parts[1] || upstream;
    if (parts.length > 2 || !upstream || seen.has(model)) throw new Error("模型名不可重复；格式为上游名 | 对外别名");
    seen.add(model);
    return { model, upstream_model: upstream };
  });
}
export function mergeDiscoveredModels(current: string, discovered: string[]) {
  const existing = new Set(parseModelLines(current).map(row => row.upstream_model));
  return [current.trim(), ...Array.from(new Set(discovered)).filter(model => !existing.has(model))].filter(Boolean).join("\n");
}
class AdminResponseError extends Error {}

async function request(path: string, body?: unknown, key?: string) {
  const response = await fetch(adminPath(path), { method: body === undefined ? "GET" : "POST", credentials: "same-origin", cache: "no-store", headers: body === undefined ? undefined : { "content-type": "application/json", "x-idempotency-key": key! }, body: body === undefined ? undefined : JSON.stringify(body) });
  const payload = await response.json().catch(() => null);
  if (!response.ok) {
    const fallback = body === undefined ? "读取请求失败，请稍后重试" : "操作失败；结果未知时请原请求重试";
    throw new AdminResponseError(adminErrorMessage(response, payload, fallback));
  }
  if (!payload?.data) throw new Error("响应未知；请勿另建批次重复提交");
  return payload.data;
}
export function UnifiedOnboarding({ open, initialChannel, channelOnly = false, modelOnly = false, onOpenChange, onSaved }: { open: boolean; initialChannel?: AdminChannel; channelOnly?: boolean; modelOnly?: boolean; onOpenChange: (open: boolean) => void; onSaved: (notice?: string) => void }) {
  const [provider, setProvider] = useState(initialChannel?.provider ?? "");
  const [baseURL, setBaseURL] = useState("");
  const [keys, setKeys] = useState("");
  const [singleChannelName, setSingleChannelName] = useState("");
  const [singleKey, setSingleKey] = useState("");
  const [batchMode, setBatchMode] = useState(false);
  const [reason, setReason] = useState(channelOnly ? "新增渠道" : modelOnly ? "上架模型" : "");
  const [availableChannels, setAvailableChannels] = useState<Account[] | null>(null);
  const [discoveredModels, setDiscoveredModels] = useState<string[] | null>(null);
  const [modelSearch, setModelSearch] = useState("");
  const [accounts, setAccounts] = useState<Account[]>(initialChannel ? [initialChannel] : []);
  const [routeDrafts, setRouteDrafts] = useState<Record<string, { priority: string; weight: string }>>({});
  const [capabilities, setCapabilities] = useState({ supports_vision: false, supports_function_calling: false, supports_json_mode: false, supports_thinking: false, supports_streaming: false });
  const [modelText, setModelText] = useState<Record<string, string>>({});
  const [price, setPrice] = useState({ input: "", output: "", context: "" });
  const [salesPolicy,setSalesPolicy]=useState<SalesPolicy|null>(null);
  const [kind,setKind]=useState<'text'|'image'>('text');
  const [imageDrafts, setImageDrafts] = useState<Record<string, ImageDraft>>({});
  const [imagePrices, setImagePrices] = useState<Record<string, { unitPrice: string; salesPolicy: SalesPolicy | null }>>({});
  const [drafts, setDrafts] = useState<Record<string, Draft>>({});
  const [routing, setRouting] = useState<Record<string, ChannelMapping[]>>({});
  const [completed, setCompleted] = useState<string[]>([]);
  const [verified, setVerified] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [batch, setBatch] = useState<Batch | null>(null);
  const [attempted, setAttempted] = useState(false);
  const [result, setResult] = useState<{ item_id: string; status: string; code?: string; channel?: Account }[]>([]);
  const running = useRef(false);
  useEffect(() => {
    if (!open || !initialChannel) return;
    let cancelled = false;
    void request('/api/channels/' + initialChannel.id + '/mappings').then((items: ChannelMapping[]) => {
      if (!Array.isArray(items)) throw new Error('渠道映射未知');
      if (!cancelled) setRouting(value => ({ ...value, [initialChannel.id]: items }));
    }).catch(reason => { if (!cancelled) setError(reason.message); });
    return () => { cancelled = true; };
  }, [open, initialChannel]);
  // Model management reads available channels, but only fetches mappings for the selected one.
  // Avoid the old all-channel N+1 loading path for ordinary model creation.
  useEffect(() => {
    if (!open || !modelOnly || initialChannel) return;
    let cancelled = false;
    void (async () => {
      const items: Account[] = [];
      for (let page = 1; page <= 20; page++) {
        const data = await request(`/api/channels?status=active&page_size=100&page=${page}`);
        if (!Array.isArray(data.items)) throw new Error("渠道列表格式无效");
        items.push(...data.items);
        if (items.length >= data.total || data.items.length < 100) {
          if (!cancelled) setAvailableChannels(items);
          return;
        }
      }
      throw new Error("渠道太多，请先通过渠道管理检查可用渠道");
    })().catch(reason => { if (!cancelled) setError(reason instanceof Error ? reason.message : "读取渠道失败"); });
    return () => { cancelled = true; };
  }, [open, modelOnly, initialChannel]);
  async function run(action: () => Promise<void>) {
    if (running.current) return;
    running.current = true;
    setBusy(true); setError(null);
    try { await action(); } catch (error) { setError(error instanceof Error ? error.message : "批量操作失败"); } finally { running.current = false; setBusy(false); }
  }
  function close(next: boolean, completedSave = false) {
    if (!completedSave && busy) return;
    // Unknown write results must be reconciled, but must not trap the operator
    // after an expired session or a network error.
    if (!next && unresolved && !completedSave) {
      if (!channelOnly || !window.confirm("保存结果尚未确认。关闭后会丢失当前幂等键；再次添加前请先在渠道列表核对是否已创建。确认退出？")) return;
    }
    if (!next) {
      setKeys(""); setSingleChannelName(""); setSingleKey(""); setBatchMode(false);
      setBatch(null); setAccounts([]); setModelText({}); setResult([]);
      setVerified(false); setDrafts({}); setCompleted([]); setAttempted(false);
      setRouteDrafts({}); setRouting({}); setPrice({ input: "", output: "", context: "" });setSalesPolicy(null);
      setCapabilities({ supports_vision: false, supports_function_calling: false, supports_json_mode: false, supports_thinking: false, supports_streaming: false });
      setImageDrafts({}); setImagePrices({}); setKind("text");
      setProvider(initialChannel?.provider ?? ""); setBaseURL(""); setDiscoveredModels(null); setModelSearch(""); setReason(channelOnly ? "新增渠道" : modelOnly ? "上架模型" : "");
    }
    onOpenChange(next);
  }
  async function makeChannelPreview(): Promise<Batch> {
    if (!verified) throw new Error("请先完成一次敏感操作验证");
    if (/\/v1(?:\/chat\/completions|\/models)\/?$/.test(new URL(baseURL).pathname)) throw new Error("请使用 API 根地址");
    const body = batchChannelsSchema.parse({ reason, items: (batchMode ? parseAccountLines(keys) : parseSingleAccount(singleChannelName, singleKey)).map(row => ({ item_id: row.item_id, credential: row.credential, channel: { name: row.name, provider: provider.trim() || "openai", adapter_type: "openai-compatible", base_url: baseURL, region: "", settings: { group: "default" }, default_priority: 100, default_weight: 1, status: "active" } })) });
    const key = clientIdempotencyKey();
    const preview = await request("/api/channels/batch/preview", body, key);
    return { path: "/api/channels/batch", body, key, preview };
  }
  async function previewChannels() {
    const frozen = await makeChannelPreview();
    setBatch(frozen); setAttempted(false); setResult([]);
  }
  // Single-channel mode follows NewAPI's one-save interaction. The existing
  // preview and apply Business contracts remain mandatory underneath the UI.
  async function saveSingleChannel() {
    const frozen = batch ?? await makeChannelPreview();
    if (!batch) { setBatch(frozen); setAttempted(false); setResult([]); }
    await apply(frozen);
  }
  async function loadExisting() {
    const items: Account[] = [];
    for (let page = 1; ; page++) {
      const data = await request(`/api/channels?status=active&page_size=100&page=${page}`);
      if (!Array.isArray(data.items)) throw new Error("渠道列表未知");
      items.push(...data.items);
      if (items.length >= data.total || data.items.length < 100) break;
    }
    const pairs: Record<string, ChannelMapping[]> = {};
    for (const account of items) pairs[account.id] = await request(`/api/channels/${account.id}/mappings`);
    setAccounts(provider.trim() ? items.filter(item => item.provider === provider.trim()) : items); setRouting(pairs); setModelText({}); setDrafts({});
  }
  async function discover(account: Account) {
    const models: unknown = await request(`/api/channels/${account.id}/models`);
    if (!Array.isArray(models) || !models.every(model => typeof model === "string" && !/[\r\n|]/.test(model))) throw new Error("上游模型列表格式不正确，请手动导入");
    if (modelOnly) {
      setDiscoveredModels([...new Set(models)]);
      return;
    }
    setModelText(value => ({ ...value, [account.id]: mergeDiscoveredModels(value[account.id] || "", models) }));
  }
  async function previewMappings() {
    if (!verified) throw new Error("请先完成一次敏感操作验证");
    const rows = accounts.flatMap(account => parseModelLines(modelText[account.id] || "").map(mapping => ({ account, ...mapping, id: `${account.id}:${mapping.model}` })));
    if (!rows.length || rows.length > 100) throw new Error("每批需要1–100个渠道模型组合");
    const prices = new Map<string, AdminPricing | null>();
    const local: Record<string, ChannelMapping[]> = {};
    for (const account of accounts) local[account.id] = await request(`/api/channels/${account.id}/mappings`);
    setRouting(local);
    for (const row of rows) {
      // 已有映射只保留；旧模型价格不应阻断其它渠道的新增映射。
      if (local[row.account.id].some(mapping => mapping.model === row.model) || prices.has(row.model)) continue;
      const response = await fetch(adminPath(`/api/models/${encodeURIComponent(row.model)}`), { credentials: "same-origin", cache: "no-store" });
      const payload = await response.json().catch(() => null);
      if (response.status === 404) { prices.set(row.model, null); continue; }
      if (!response.ok || !onboardingPricingEnvelopeSchema.safeParse(payload).success || payload.data.model !== row.model) throw new Error(`${row.model} 价格未知或含缓存折扣，已停止；请核实高级配置`);
      prices.set(row.model, payload.data);
    }
    const operations: Operation[] = [];
    const bases = new Map<string, Draft>();
    const imageProviders = new Map<string, string>();
    const preview: Preview = { preview_hash: "", items: [] };
    const observed = new Date().toISOString();
    // 全部行先校验，任何成本不兼容都不发送写请求。
    for (const row of rows) {
      if (local[row.account.id].some(mapping => mapping.model === row.model)) {
        preview.items.push({ model: row.model, name: row.account.name, action: "已有映射，保留" }); continue;
      }
      const existing = prices.get(row.model)!;
      if (kind === "image") {
        const label = row.account.name + " / " + row.model;
        const draft = imageDrafts[imageDraftKey(row.account.id, row.model, row.upstream_model)] ?? emptyImageDraft;
        if (!draft.compatible || !draft.source.trim()) throw new Error(label + " 需要采购来源与逐项兼容确认");
        if (existing && existing.type !== "image") throw new Error(label + " 已有模型类型不同，请使用新的公开身份");
        const supplier = existing?.provider ?? imageProviders.get(row.model) ?? row.account.provider;
        if (supplier !== row.account.provider) throw new Error(label + " 采购供应商与公开模型身份不同，请使用独立公开模型");
        imageProviders.set(row.model, supplier);
        const detail: AdminChannel = await request(`/api/channels/${row.account.id}`);
        if (!detail.credential?.secret_fingerprint || detail.provider !== supplier) throw new Error(label + " 渠道采购身份已变更或未知");
        const declaredPrice = Object.hasOwn(imagePrices, row.model) ? imagePrices[row.model] : undefined;
        const retail = existing?.unit_price ?? declaredPrice?.unitPrice;
        const base = bases.get(row.model);
        const cost = draft.costInput.trim();
        const costBase = existing?.cost_unit_price ?? base?.costInput ?? cost;
        const ratio = exactCostRatio(costBase, costBase, cost, cost);
        const firstImage = !existing && !base;
        if (firstImage) bases.set(row.model, { ...emptyDraft, costInput: cost });
        const fixedRoute = local[row.account.id][0];
        const route = routeDrafts[row.account.id];
        const pair = route ? { priority: Number(route.priority), weight: Number(route.weight) } : fixedRoute ?? { priority: row.account.default_priority, weight: row.account.default_weight };
        if (local[row.account.id].some(mapping => mapping.priority !== pair.priority || mapping.weight !== pair.weight)) throw new Error(label + " 请沿用渠道既有路由参数");
        // All new explicit profiles use the dedicated step-up contract review.
        const effectiveAt = draft.effective ? Date.parse(draft.effective) : Date.parse(observed);
        if (!Number.isFinite(effectiveAt)) {
          throw new Error(label + " 需要填写有效的合同时间");
        }
        const evidence = imageOnboardingEvidenceSchema.safeParse({
          image_contract: {
            version: 1, state: "planned", scope: "real",
            supplier: row.account.provider, base_url: detail.base_url, upstream_model: row.upstream_model,
            channel_id: row.account.id, credential_fingerprint: detail.credential.secret_fingerprint,
            currency: "CNY", unit: "per_image", operation: "generation", size: "NOT_APPLICABLE",
            all_allowed_sizes_confirmed: draft.allSizes, price_source: draft.source.trim(),
            rules_source: draft.contractSource.trim(), contract_version: draft.contractVersion.trim(),
            effective_from: new Date(effectiveAt).toISOString(), success_rule: "final_output",
            zero_output_rule: "hold", failure_rule: "hold",
            timeout_rule: "hold", partial_rule: "hold", input_image_rule: "NOT_APPLICABLE",
          },
          image_capabilities: {
            version: 1, operation: "generation", request_profile: draft.profile, size_mode: draft.sizeMode,
            default_size: draft.defaultSize.trim() || null, allowed_sizes: imageOptions(draft.sizes),
            custom_size: draft.sizeMode === "custom_range" ? Object.fromEntries(Object.entries(draft.dimensions).map(([key, value]) => [key, /^\d+$/.test(value) ? Number(value) : null])) : null,
            max_n: 1, streaming: false, quality_values: imageOptions(draft.qualities), style_values: imageOptions(draft.styles),
            output_formats: imageOptions(draft.formats), supports_watermark: draft.watermark,
            rules_source: draft.capabilitySource, confirmed: draft.capabilityConfirmed,
          },
          ...(existing ? { pricing_revision: existing.revision } : {}),
        });
        if (!evidence.success) throw new Error(label + " 图片能力或合同无效：" + evidence.error.issues[0].message);
        const common = {
          model: row.model, channel_id: row.account.id, upstream_model: row.upstream_model, ...pair,
          cost_ratio: ratio, verification_evidence: evidence.data, status: firstImage ? "active" : "disabled", reason,
        };
        const parsed = firstImage
          ? createModelPricingSchema.safeParse({
              ...common, sales_policy: null, display_name: row.model, provider: row.account.provider,
              type: "image", pricing_unit: "per_image", api_format: "openai", input_price: null, output_price: null,
              unit_price: retail, cost_input_price: null, cost_output_price: null, cost_unit_price: costBase,
              cache_hit_ratio: "1.0000", cost_cache_hit_ratio: null, max_context: 1,
            })
          : createChannelMappingSchema.safeParse(common);
        if (!parsed.success) throw new Error(label + " 需要明确的人民币每张售价与采购成本，请检查配置");
        const { reason: _reason, ...body } = parsed.data;
        operations.push({ id: row.id, model: row.model, path: firstImage ? "/api/models" : `/api/channels/${row.account.id}/mappings`, body, key: clientIdempotencyKey(), frozen: firstImage || Boolean(existing) });
        preview.items.push({
          model: row.model, name: row.account.name, upstream_model: row.upstream_model,
          action: "保存未启用的渠道候选",
          retail: `${retail}元/张（预计毛利 ${(Number(retail) - Number(cost)).toFixed(6)}元）`,
          cost_ratio: ratio, image_capabilities: evidence.data.image_capabilities,
        });
        continue;
      }
      const draft = drafts[row.id] ?? emptyDraft;
      if (!draft.compatible || !draft.source.trim()) throw new Error(`${row.account.name} / ${row.model} 需要成本来源与逐项兼容确认`);
      const base = bases.get(row.model);
      const first = !existing && !base;
      const ratio = exactCostRatio(existing?.cost_input_price ?? base?.costInput ?? draft.costInput, existing?.cost_output_price ?? base?.costOutput ?? draft.costOutput, draft.costInput, draft.costOutput);
      if (first) bases.set(row.model, draft);
      const evidence = onboardingEvidenceSchema.parse({ price_source: { kind: "manual_account", reference: draft.source.trim(), currency: "CNY", unit: "per_million_tokens", channel_id: row.account.id, observed_at: observed, input: draft.costInput, output: draft.costOutput }, compatibility_confirmed: true, upstream_call_verified: false, ...(existing ? { pricing_revision: existing.revision } : {}) });
      const fixed = local[row.account.id][0];
      const route = routeDrafts[row.account.id];
      const pair = route ? { priority: Number(route.priority), weight: Number(route.weight) } : fixed ?? { priority: row.account.default_priority, weight: row.account.default_weight };
      // 原生渠道共享路由参数；不得通过新映射悄悄改动已有模型。
      if (fixed && (pair.priority !== fixed.priority || pair.weight !== fixed.weight)) throw new Error(row.account.name + ' 已有路由参数必须保留；请使用独立渠道或编辑已有映射');
      if (local[row.account.id].some(mapping => mapping.priority !== pair.priority || mapping.weight !== pair.weight)) throw new Error(`${row.account.name} 已有路由参数不一致，请先核实`);
      const common = { model: row.model, channel_id: row.account.id, upstream_model: row.upstream_model, priority: pair.priority, weight: pair.weight, cost_ratio: ratio, verification_evidence: evidence, status: "active", reason };
      const parsed = first
        ? createModelPricingSchema.safeParse({ ...common,sales_policy:salesPolicy, ...capabilities, display_name: row.model, provider: row.account.provider, type: "text", pricing_unit: "per_token", api_format: "openai", input_price: price.input, output_price: price.output, unit_price: null, cost_input_price: draft.costInput, cost_output_price: draft.costOutput, cost_unit_price: null, cache_hit_ratio: "1.0000", cost_cache_hit_ratio: "1.0000", max_context: Number(price.context) })
        : createChannelMappingSchema.safeParse(common);
      if (!parsed.success) throw new Error("新模型需要明确填写售价、成本和上下文长度；请检查变更原因与映射资料");
      const { reason: _reason, ...body } = parsed.data;
      operations.push({ id: row.id, model: row.model, path: first ? "/api/models" : `/api/channels/${row.account.id}/mappings`, body, key: clientIdempotencyKey(), frozen: first || Boolean(existing) });
      preview.items.push({ model: row.model, name: row.account.name, action: first ? "新建公开模型及首个映射" : "仅新增映射，保留全局价格", retail: existing ? existing.input_price + " / " + existing.output_price + "（复用 R" + existing.revision + "）" : price.input + " / " + price.output, upstream_model: row.upstream_model, cost_ratio: ratio });
    }
    if (kind === "image") {
      for (const item of preview.items) {
        if (!item.image_capabilities) continue;
        const declared = JSON.stringify(item.image_capabilities);
        if (preview.items.some(other => other !== item && other.model === item.model && other.image_capabilities && JSON.stringify(other.image_capabilities) !== declared) ||
            accounts.some(account => local[account.id].some(mapping => mapping.model === item.model &&
              JSON.stringify(imageCapabilitiesSchema.safeParse(mapping.verification_evidence?.image_capabilities).data) !== declared))) {
          item.action += "（其它渠道能力不同或未声明）";
        }
      }
    }
    setBatch({ path: "models", body: {}, key: "", preview, operations }); setAttempted(false); setResult([]);
  }
  async function apply(selectedBatch: Batch | null = batch) {
    if (!selectedBatch || !verified) return;
    setAttempted(true);
    if (selectedBatch.operations) {
      for (const operation of selectedBatch.operations) {
        if (operation.state) continue;
        if (operation.rejected) throw new Error("请重新检查未保存项目");
        if (!operation.frozen) {
          const model = await request(`/api/models/${encodeURIComponent(operation.model)}`);
          const parsed = onboardingPricingEnvelopeSchema.safeParse({ data: model });
          if (!parsed.success || model.model !== operation.model) throw new Error("新模型价格版本未知，尚未提交依赖映射");
          if ("image_contract" in (operation.body.verification_evidence as object)) {
            const created = selectedBatch.operations.find(item => item.model === operation.model && item.path === "/api/models")!;
            if (model.type !== "image" || Number(model.unit_price) !== Number(created.body.unit_price) || Number(model.cost_unit_price) !== Number(created.body.cost_unit_price)) {
              operation.rejected = true; setBatch({ ...selectedBatch });
              throw new Error("新图片模型售价或采购基准已变化，尚未提交依赖映射");
            }
            operation.body = { ...operation.body, verification_evidence: { ...(operation.body.verification_evidence as object), pricing_revision: model.revision } };
            operation.frozen = true;
          } else {
          const evidence = operation.body.verification_evidence as ReturnType<typeof onboardingEvidenceSchema.parse>;
          const created = selectedBatch.operations.find(item => item.model === operation.model && item.path === "/api/models")!;
          if (Number(model.input_price) !== Number(created.body.input_price) || Number(model.output_price) !== Number(created.body.output_price) || exactCostRatio(model.cost_input_price, model.cost_output_price, evidence.price_source.input, evidence.price_source.output) !== operation.body.cost_ratio) {
            operation.rejected = true; setBatch({ ...selectedBatch });
            throw new Error("新模型售价或成本已变化，尚未提交依赖映射；请重新检查未保存项目");
          }
          // 版本读取成功后冻结请求；未知写结果只重放原 body/key。
          operation.body = { ...operation.body, verification_evidence: { ...evidence, pricing_revision: model.revision } };
          operation.frozen = true;
          }
        }
        operation.attempted = true;
        const response = await fetch(adminPath(operation.path), { method: "POST", credentials: "same-origin", headers: { "content-type": "application/json", "x-idempotency-key": operation.key }, body: JSON.stringify(operation.body) });
        const payload = await response.json().catch(() => null);
        if (!response.ok) {
          const mapping = operation.path !== "/api/models";
          if (mapping && response.status === 400 && payload?.code === "VALIDATION_ERROR" || response.status === 409 && (payload?.code === "PRICING_REVISION_CONFLICT" || mapping && payload?.code === "CHANNEL_ROUTING_CONFLICT")) operation.rejected = true;
          if (response.status === 401 || response.status === 403) setVerified(false);
          setBatch({ ...selectedBatch });
          throw new Error(adminErrorMessage(response, payload, "保存失败；保留原请求重试"));
        }
        if (!payload?.data || payload.data.model !== operation.model || operation.path !== "/api/models" && payload.data.channel_id !== operation.body.channel_id) throw new Error("保存结果未知；保留原请求与幂等键重试");
        operation.state = payload.data.configuration_state ?? "configured_pending_sync";
        if (operation.path !== "/api/models") operation.mapping = payload.data;
        if (typeof payload.data.serving === "boolean") operation.serving = payload.data.serving;
        setBatch({ ...selectedBatch });
      }
      onSaved(); return;
    }
    // 新一轮未知结果不能沿用上一轮明确失败来解除锁定。
    setResult([]);
    const data = await request(selectedBatch.path, { ...selectedBatch.body, preview_hash: selectedBatch.preview.preview_hash }, selectedBatch.key);
    const expected = selectedBatch.body.items as { item_id: string; channel: Account }[];
    if (!Array.isArray(data.items) || data.items.length !== expected.length || new Set(data.items.map((row: { item_id: string }) => row.item_id)).size !== expected.length || new Set(data.items.filter((row: { status: string }) => row.status !== "failed").map((row: { channel?: Account }) => row.channel?.id)).size !== data.items.filter((row: { status: string }) => row.status !== "failed").length || data.items.some((row: { item_id: string; status: string; channel?: Account }) => {
      const original = expected.find(item => item.item_id === row.item_id);
      return !original || !["applied", "preserved", "failed"].includes(row.status) || row.status !== "failed" && (!row.channel || !/^[a-f0-9]{32}$/.test(row.channel.id) || row.channel.name !== original.channel.name || row.channel.provider !== original.channel.provider);
    })) throw new Error("批量结果未知；保留当前请求与幂等键重试");
    setResult(data.items);
    if (data.items.some((row: { status: string }) => row.status === "failed")) throw new Error("部分项目失败；保留原请求重试，不会重新创建已成功项目");
    setAccounts(value => [...value.filter(account => !data.items.some((row: { channel: Account }) => row.channel.id === account.id)), ...data.items.map((row: { channel: Account }) => row.channel)]);
    if (channelOnly && !batchMode) {
      // Creating a channel only commits encrypted credentials; a successful DB
      // write is not an upstream Key check. The existing discovery endpoint
      // performs a read-only authenticated /models call through Business policy.
      const channel = data.items[0]?.channel as Account | undefined;
      let notice = "渠道已保存，但未核实上游连接；请在渠道列表检查。";
      if (channel?.id) {
        try {
          const discovered: unknown = await request(`/api/channels/${channel.id}/models`);
          if (!Array.isArray(discovered) || !discovered.every(item => typeof item === "string")) throw new Error("上游模型列表格式不正确");
          notice = discovered.length > 0
            ? `渠道「${channel.name}」已保存，Key 和地址可读取上游模型列表。`
            : `渠道「${channel.name}」已保存，上游未返回模型。可手动填写供应商模型 ID。`;
        } catch (error) {
          const message = error instanceof AdminResponseError ? error.message : "读取上游模型列表失败，请在渠道列表重试检查。";
          notice = `渠道「${channel.name}」已保存。${message}`;
        }
      }
      onSaved(notice);
      close(false, true);
      return;
    }
    setKeys(""); setSingleKey(""); setSingleChannelName(""); setAttempted(false); setBatch(null); onSaved();
  }
  async function refresh() {
    if (!batch?.operations) return;
    for (const operation of batch.operations.filter(item => item.state)) {
      const model = await request(`/api/models/${encodeURIComponent(operation.model)}`);
      const mappings: ChannelMapping[] = await request(`/api/channels/${String(operation.body.channel_id)}/mappings`);
      operation.mapping = mappings.find(mapping => mapping.model === operation.model); operation.serving = model.serving;
    }
    setBatch({ ...batch });
  }
  function recover() {
    if (!batch?.operations) return;
    const saved = batch.operations.filter(item => item.state);
    setCompleted(value => [...new Set([...value, ...saved.map(item => item.id)])]);
    setModelText(Object.fromEntries(accounts.map(account => [account.id, parseModelLines(modelText[account.id] || "").filter(row => !saved.some(item => item.id === `${account.id}:${row.model}`)).map(row => `${row.upstream_model} | ${row.model}`).join("\n")])));
    setBatch(null); setAttempted(false);
  }
  const recoverableChannels = Boolean(batch && !batch.operations && result.some(item => item.status === "failed") && result.filter(item => item.status === "failed").every(item => safeChannelFailures.includes(item.code ?? "")));
  function recoverChannels() {
    if (!batch || !recoverableChannels) return;
    const saved = result.flatMap(item => item.channel && item.status !== "failed" ? [item.channel] : []);
    setAccounts(value => [...value.filter(account => !saved.some(item => item.id === account.id)), ...saved]);
    setCompleted(value => [...new Set([...value, ...saved.map(item => `${item.name} (${item.id})`)])]);
    const failed = new Set(result.filter(item => item.status === "failed").map(item => item.item_id));
    // Failed-row recovery may contain multiple accounts; use the preserved batch format.
    setBatchMode(true);
    setKeys((batch.body.items as { item_id: string; credential: string; channel: Account }[]).filter(item => failed.has(item.item_id)).map(item => `${item.channel.name} | ${item.credential}`).join("\n"));
    setBatch(null); setAttempted(false); setResult([]);
  }
  const unresolved = Boolean(attempted && batch && (!batch.operations ? !recoverableChannels : batch.operations.some(item => item.attempted && !item.state && !item.rejected)));
  const apiAddress = <Field label="API 根地址"><input value={baseURL} onChange={event => setBaseURL(event.target.value)} placeholder="https://api.example.com" /></Field>;
  return <Dialog.Root open={open} onOpenChange={close}><Dialog.Portal><Dialog.Overlay className="dialog-overlay" /><Dialog.Content className={`dialog-content model-editor channel-editor${channelOnly ? " channel-create-drawer" : ""}`} onEscapeKeyDown={event => { if (busy || (unresolved && !channelOnly)) event.preventDefault(); }} onPointerDownOutside={event => event.preventDefault()}>
    <DialogHeading title={channelOnly ? "添加渠道" : modelOnly ? "添加模型" : "渠道与模型上架"} description={channelOnly ? "输入名称、API 地址和 Key，完成渠道连接。" : modelOnly ? "选择一个已有渠道，获取或填写模型 ID，再设置售价及必要成本。" : "选择渠道并配置模型、定价和映射；尚未确认的图片计费规则不开放 Serving。"} />
    <ErrorSummary message={error} />
    <div className="editor-form">
      <Security verified={verified} onVerified={() => setVerified(true)} />
      {completed.length > 0 && <p role="status">此前已保存：{completed.join("、")}；本次不会重新创建。</p>}
      {channelOnly && unresolved && <p role="alert">保存结果未知，已冻结原请求以防重复创建。可用原请求重试，或退出后先核对渠道列表再重新添加。</p>}
      {channelOnly && <small>动态口令用于管理员写入授权，并非 API Key 验证；保存后将自动尝试读取上游模型列表。</small>}
      {!modelOnly && <fieldset disabled={busy || Boolean(batch)} className="editor-form">
        {channelOnly ? <Field label="服务商"><select value={provider} onChange={event => setProvider(event.target.value)}>
          <option value="">其他 OpenAI 兼容服务商</option>
          <option value="deepseek">DeepSeek</option>
          <option value="kimi">Kimi</option>
          <option value="qwen">通义</option>
          <option value="sensenova">SenseNova</option>
        </select></Field> : <Field label="渠道类型"><select onChange={event => { setProvider(event.target.value === "sensenova" ? "sensenova" : ""); setBaseURL(current => current === "" || current === "https://token.sensenova.cn" ? (event.target.value === "sensenova" ? "https://token.sensenova.cn" : "") : current); }}><option value="openai">OpenAI 兼容接口</option><option value="sensenova">SenseNova（OpenAI 兼容）</option></select></Field>}
        <ChannelConnectionForm
          name={singleChannelName} onNameChange={setSingleChannelName}
          credential={singleKey} onCredentialChange={setSingleKey}
          batchMode={batchMode} onBatchModeChange={setBatchMode}
          batchText={keys} onBatchTextChange={setKeys}
          hidden={Boolean(batch)} disabled={busy || Boolean(batch)} apiAddress={channelOnly ? apiAddress : undefined}
        />
        {!channelOnly && <>{apiAddress}<Field label="服务商逻辑分组"><input value={provider} onChange={event => setProvider(event.target.value)} /></Field></>}
        {!channelOnly && <Field label="变更原因"><input value={reason} maxLength={500} onChange={event => setReason(event.target.value)} /></Field>}
        {(!channelOnly || batchMode) && <p>同一服务商账号下的多个 Key 共享原有额度与限流。</p>}
        {channelOnly && !batchMode
          ? !batch && <button type="button" className="button button--primary" disabled={!verified} onClick={() => void run(saveSingleChannel)}>保存并检查连接</button>
          : <button type="button" className="button button--primary" disabled={!verified} onClick={() => void run(previewChannels)}>预览批量渠道</button>}
        {!channelOnly && <button type="button" className="button button--quiet" onClick={() => void run(loadExisting)}>选择已有活动渠道</button>}
      </fieldset>}
      {modelOnly && initialChannel && <p>当前渠道：<strong>{initialChannel.name}</strong> · {initialChannel.provider}</p>}
      {modelOnly && !initialChannel && <div className="editor-form">
        <label className="field"><span>选择已有渠道</span>
          <select aria-label="选择已有渠道" value={accounts[0]?.id ?? ""} disabled={busy || Boolean(batch)}
            onChange={event => void run(async () => {
              setDiscoveredModels(null); setModelSearch("");
              const account = availableChannels?.find(item => item.id === event.target.value);
              if (!account) { setAccounts([]); setRouting({}); return; }
              const mappings: ChannelMapping[] = await request(`/api/channels/${account.id}/mappings`);
              if (!Array.isArray(mappings)) throw new Error("模型映射列表无效");
              setAccounts([account]); setRouting({ [account.id]: mappings });
              setModelText({}); setDrafts({}); setRouteDrafts({});
            })}>
            <option value="">请选择渠道</option>
            {availableChannels?.map(item => <option key={item.id} value={item.id}>{item.name} · {item.provider}</option>)}
          </select>
        </label>
        {availableChannels?.length === 0 && <p>没有已启用渠道。<a href={adminPath("/channels")}>先添加渠道</a></p>}
        <small>选择渠道后，可读取上游模型或手动填写模型 ID。</small>
      </div>}
      {!channelOnly && <><fieldset disabled={busy || Boolean(batch)} className="editor-form">
        {accounts.length > 0 && <>
          <p><strong>{modelOnly ? "模型与定价" : "第二步：模型配置与定价（可选，先保存渠道）"}</strong></p>
        <Field label="模型类型"><select value={kind} onChange={event=>setKind(event.target.value as 'text'|'image')}><option value="text">文本 · 元 / 百万 Tokens</option><option value="image">图片生成 · 元 / 张</option></select></Field>
        {kind === "text" && (modelOnly
          ? <details><summary>高级：每日销售定价策略</summary><SalesPolicyFields value={salesPolicy} onChange={setSalesPolicy} kind={kind} inputPrice={price.input} outputPrice={price.output} unitPrice={price.input} /></details>
          : <SalesPolicyFields value={salesPolicy} onChange={setSalesPolicy} kind={kind} inputPrice={price.input} outputPrice={price.output} unitPrice={price.input} />)}
        {kind === "image" && <><strong>固定按实际最终输出张数计费</strong><p>文生图固定单张，关闭流式输出。已有公开模型沿用售价，各渠道分别声明能力和采购合同。</p></>}
        </>}
        {accounts.map(account => <div key={account.id} className="field"><strong>{account.name}</strong><div className="form-grid">{([['priority', 'Priority（数值越大越优先）'], ['weight', 'Weight（同级分流权重）']] as const).map(([field, label]) => <Field key={field} label={account.name + ' ' + label}><input inputMode="numeric" value={routeDrafts[account.id]?.[field] ?? String(field === 'priority' ? routing[account.id]?.[0]?.priority ?? account.default_priority : routing[account.id]?.[0]?.weight ?? account.default_weight)} onChange={event => setRouteDrafts(value => ({ ...value, [account.id]: { priority: value[account.id]?.priority ?? String(routing[account.id]?.[0]?.priority ?? account.default_priority), weight: value[account.id]?.weight ?? String(routing[account.id]?.[0]?.weight ?? account.default_weight), [field]: event.target.value } }))} /></Field>)}</div><p>当前原生优先级 / 权重：{routing[account.id]?.length ? Array.from(new Set(routing[account.id].map(mapping => `${mapping.priority} / ${mapping.weight}`))).join("、") : `${account.default_priority} / ${account.default_weight}（无映射时默认）`}</p><button type="button" className="button button--quiet" onClick={() => void run(() => discover(account))}>获取 {account.name} 模型</button>
          {modelOnly && discoveredModels && <>
            <Field label="搜索上游模型"><input type="search" value={modelSearch} onChange={event => setModelSearch(event.target.value)} /></Field>
            <div className="onboarding-discovery">
              {discoveredModels.filter(model => model.toLowerCase().includes(modelSearch.trim().toLowerCase())).map(model => (
                <label className="checkbox-field" key={model}>
                  <input type="checkbox"
                    checked={(modelText[account.id] || "").split("\n").some(line => line.split("|")[0].trim() === model)}
                    onChange={event => {
                      const checked = event.target.checked;
                      setModelText(value => {
                        const lines = (value[account.id] || "").split("\n").filter(Boolean);
                        const selected = checked ? [...lines, model] : lines.filter(line => line.split("|")[0].trim() !== model);
                        return { ...value, [account.id]: selected.join("\n") };
                      });
                    }} />{model}
                </label>
              ))}
              {!discoveredModels.some(model => model.toLowerCase().includes(modelSearch.trim().toLowerCase())) && <small>没有匹配的上游模型，可手动填写模型 ID。</small>}
            </div>
          </>}
          <Field label={modelOnly ? `${account.name} 的模型 ID（每行一个；可选用 | 设置对外名称）` : `${account.name} 模型（上游名 | 对外别名，每行一个）`}><textarea value={modelText[account.id] || ""} onChange={event => setModelText(value => ({ ...value, [account.id]: event.target.value }))} /></Field>
          {(modelText[account.id] || "").split(/\r?\n/).map(line => line.trim()).filter(Boolean).map((line, index) => {
            const [upstream, alias] = line.split("|").map(part => part.trim());
            const model = alias || upstream;
            const id = `${account.id}:${model}`;
            if (kind === "image") {
              const key = imageDraftKey(account.id, model, upstream);
              const label = account.name + " / " + model;
              const draft = imageDrafts[key] ?? emptyImageDraft;
              const modelPrice = (Object.hasOwn(imagePrices, model) ? imagePrices[model] : undefined) ?? { unitPrice: "", salesPolicy: null };
              const margin = Number(modelPrice.unitPrice) - Number(draft.costInput);
              return <fieldset key={key + index} className="pricing-fieldset"><legend>{label}</legend>
                {routing[account.id]?.some(mapping => mapping.model === model) ? <p>已有映射，保留。</p> : <>
                  <Field label="图片售价（人民币元 / 张）"><input inputMode="decimal" value={modelPrice.unitPrice} onChange={event => setImagePrices(value => ({ ...value, [model]: { ...modelPrice, unitPrice: event.target.value } }))} /></Field>
                  <p>图片模型首期仅支持固定单张售价，暂不支持按时段销售倍率。</p>
                  <ImageModelFields label={label} draft={draft} onChange={patch => setImageDrafts(value => ({ ...value, [key]: { ...(value[key] ?? emptyImageDraft), ...patch } }))} />
                  {modelPrice.unitPrice && draft.costInput && <p role={margin < 0 ? "alert" : undefined} className={margin < 0 ? "form-error" : undefined}>预计毛利：{margin.toFixed(6)} 元 / 张 {margin < 0 ? "（负毛利，请核对售价与采购成本）" : ""}</p>}
                </>}
              </fieldset>;
            }
            const draft = drafts[id] ?? emptyDraft;
            return <fieldset key={`${id}:${index}`} className="pricing-fieldset"><legend>{account.name} / {model}</legend>{routing[account.id]?.some(mapping => mapping.model === model) ? <p>已有映射，保留；不修改价格、成本或路由。</p> : <><div className="form-grid">{([["costInput", "输入成本"], ["costOutput", "输出成本"], ["source", "账户成本资料来源（勿填密钥）"]] as const).map(([field, label]) => <Field key={field} label={`${account.name} / ${model} ${label}`}><input value={draft[field]} onChange={event => setDrafts(value => ({ ...value, [id]: { ...(value[id] ?? emptyDraft), [field]: event.target.value } }))} /></Field>)}</div><label className="checkbox-field"><input type="checkbox" checked={draft.compatible} onChange={event => setDrafts(value => ({ ...value, [id]: { ...(value[id] ?? emptyDraft), compatible: event.target.checked } }))} />{account.name} / {model} 已核对模型身份、协议、上下文、流式、权限、区域与成本口径兼容</label></>}</fieldset>;
          })}
        </div>)}
        {accounts.length > 0 && kind==="text" && <><p>每个账号单独发现或手动填写。读取失败可手动填写；不代表调用验证。单位：人民币元 / 百万 Tokens；未知成本不补零。已有映射及全局价格保留。</p><strong>新文本模型价格模板：仅应用本次新增公开模型</strong><p>文本售价按人民币元 / 百万 Token 填写。</p><div className="form-grid">{([["supports_vision", "视觉输入"], ["supports_function_calling", "函数调用"], ["supports_json_mode", "JSON 模式"], ["supports_thinking", "思考模式"], ["supports_streaming", "流式输出"]] as const).map(([field, label]) => <label key={field} className="checkbox-field"><input type="checkbox" checked={capabilities[field]} onChange={event => setCapabilities(value => ({ ...value, [field]: event.target.checked }))} />{label}</label>)}</div><div className="form-grid">{([["input", "输入售价"], ["output", "输出售价"], ["context", "上下文长度"]] as const).map(([name, label]) => <Field key={name} label={label}><input inputMode="decimal" value={price[name]} onChange={event => setPrice({ ...price, [name]: event.target.value })} /></Field>)}</div><p>新模型缓存比例固定1.0000，未经核实能力全部关闭。共享模型以首个渠道成本为基准；其它渠道必须能表达为相同输入/输出精确倍率。发布不代表调用或计费核验通过。</p><button type="button" className="button button--primary" disabled={!verified} onClick={() => void run(previewMappings)}>{modelOnly ? "核对模型配置" : "预览模型价格与映射"}</button></>}
      </fieldset>
      {accounts.length>0&&kind==="image"&&<button type="button" className="button button--primary" disabled={!verified} onClick={()=>void run(previewMappings)}>{modelOnly ? "核对图片模型" : "预览图片价格与映射"}</button>}</>}
      {channelOnly && !batchMode && batch && <button className="button button--primary" type="button" disabled={busy || !verified} onClick={() => void run(() => apply(batch))}>使用原请求重试保存</button>}
      {channelOnly && accounts.length > 0 && <p role="status">渠道已保存。<a href={adminPath("/models")}>去模型与价格配置</a>，再选择上架模型；这里不要求填写图片售价或合同信息。</p>}
      {batch && <div className="editor-form"><strong>确认本次预览（不含 Key 明文）</strong><ul>{batch.preview.items.map((item, index) => <li key={index}>{String(item.name || item.model)} · {String(item.model || "")} · {String(item.action || item.provider)} {item.upstream_model ? `→ ${String(item.upstream_model)}` : ""} {item.retail ? `售价 ${String(item.retail)}` : ""} {item.cost_ratio ? `成本倍率 ${String(item.cost_ratio)}` : ""} {item.image_capabilities ? `${(item.image_capabilities as ImageCapabilities).request_profile} / ${(item.image_capabilities as ImageCapabilities).default_size ?? (item.image_capabilities as ImageCapabilities).size_mode}` : ""} {item.credential_fingerprint ? `指纹 ${String(item.credential_fingerprint).slice(0, 12)}` : ""}</li>)}</ul>
        {batch.operations?.map(operation => {
          const evidence = operation.body.verification_evidence as {
            image_contract?: { state: "planned" | "confirmed" };
            image_capabilities?: ImageCapabilities;
          };
          const contract = evidence.image_contract;
          const needsAdapter = evidence.image_capabilities && evidence.image_capabilities.request_profile !== "openai_images";
          const configurationOnly = contract && (contract.state === "planned" || needsAdapter || operation.body.status === "disabled");
          const synchronized = operation.mapping && operation.mapping.desired_version > 0 && operation.mapping.desired_version === operation.mapping.synced_version;
          return <article key={operation.id}>
            <strong>{operation.id}</strong>
            <p>保存：{operation.state ? "已保存" : operation.rejected ? "明确拒绝，未保存" : "未确认"} · 价格{contract ? "配置" : ""}：{operation.state ? contract ? "已保存" : "已确认" : "待保存"}
              {contract && <> · 固定价合同：{contract.state === "planned" ? "待确认" : operation.state ? "已确认" : "待保存"}</>}
              {" · Mirror："}{configurationOnly ? "配置候选，未提交镜像" : synchronized ? "已同步" : "待同步或未知"}
              {" · Serving："}{operation.serving === undefined ? "UNKNOWN" : operation.serving ? "开启" : "关闭"}
            </p>
            {operation.state && contract?.state === "planned" && <p>候选已保存，当前不可调用。请在渠道模型映射列表选择「审核图片合同」，确认后等待 Mirror 同步，再单独申请开启 Serving。</p>}
            {operation.state && contract?.state === "confirmed" && needsAdapter && <p>配置已保存，待适配器发布证据与受控审核，当前不可调用</p>}
            <p>真实调用：NOT_RUN · 计费核验：NOT_RUN</p>
          </article>;
        })}

        {!(channelOnly && !batchMode) && <button className="button button--primary" type="button" disabled={busy || !verified || Boolean(batch.operations?.every(item => item.state)) || Boolean(batch.operations?.some(item => item.rejected))} onClick={() => void run(apply)}>{attempted ? "使用原请求与幂等键重试" : "确认并提交当前批次"}</button>}
        {!attempted && <button type="button" className="button button--quiet" onClick={() => setBatch(null)}>返回修改</button>}
        {attempted && !unresolved && batch.operations?.some(item => item.rejected) && <button type="button" className="button button--quiet" onClick={recover}>重新检查未保存项目</button>}
        {recoverableChannels && <button type="button" className="button button--quiet" disabled={busy} onClick={recoverChannels}>重新检查失败渠道</button>}
        {attempted && batch.operations && <button type="button" className="button button--quiet" disabled={busy} onClick={() => void run(refresh)}>刷新保存与同步状态</button>}
        <small>结果未知时保留页面，原请求原幂等键主动重试；已成功项跳过。刷新浏览器会丢失本地请求，请先核对已保存配置。</small></div>}
      {!channelOnly && result.length > 0 && <ul aria-label="批量结果">{result.map(row => <li key={row.item_id}>{row.item_id} · {row.status} {row.code || ""}</li>)}</ul>}
      <button type="button" className="button button--quiet" disabled={busy || (unresolved && !channelOnly)} onClick={() => close(false)}>{channelOnly && unresolved ? "退出并核对" : "关闭"}</button>
    </div>
  </Dialog.Content></Dialog.Portal></Dialog.Root>;
}
