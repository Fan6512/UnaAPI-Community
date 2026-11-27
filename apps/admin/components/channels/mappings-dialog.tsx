"use client";

import { UpstreamModelField } from "@/components/channels/upstream-model-field";
import { UnifiedOnboarding } from "@/components/channels/unified-onboarding";

import { adminErrorMessage } from "@/lib/admin-error";

import * as Dialog from "@radix-ui/react-dialog";
import { FormEvent, useCallback, useEffect, useRef, useState } from "react";
import { LoaderCircle, PencilLine, RefreshCw } from "lucide-react";
import { OutboxState } from "@/components/channels/channel-row";
import { ErrorSummary } from "@/components/error-summary";
import {
  DialogActions,
  DialogHeading,
  Field,
  Security,
} from "@/components/channels/editor-parts";
import type { AdminRole } from "@/lib/admin-types";
import { clientIdempotencyKey } from "@/lib/client-idempotency";
import type {
  AdminChannel,
  ChannelMapping,
  ChannelStatus,
} from "@/lib/channel-types";
import { adminPath } from "@/lib/paths";
import { imageContractSchema } from "@/lib/onboarding-evidence";
import { imageCapabilitiesSchema } from "@/lib/image-capabilities";

type MappingDraft = {
  model: string;
  upstream_model: string;
  priority: string;
  weight: string;
  cost_ratio: string;
  status: ChannelStatus;
  verification_evidence: string;
  reason: string;
};

const blankMapping: MappingDraft = {
  model: "",
  upstream_model: "",
  priority: "100",
  weight: "1",
  cost_ratio: "1.0000",
  status: "active",
  verification_evidence: '{"verified":false}',
  reason: "",
};
export function MappingsDialog({
  target,
  role,
  onOpenChange,
  onChanged,
}: {
  target: AdminChannel | null;
  role: AdminRole;
  onOpenChange: (open: boolean) => void;
  onChanged: () => void;
}) {
  const [items, setItems] = useState<ChannelMapping[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [editor, setEditor] = useState<ChannelMapping | null>(null);
  const [review, setReview] = useState<ChannelMapping | null>(null);
  const [quickOpen, setQuickOpen] = useState(false);
  const [notice, setNotice] = useState<string | null>(null);
  const load = useCallback(async () => {
    if (!target) return;
    setLoading(true);
    setError(null);
    try {
      const response = await fetch(
        adminPath(`/api/channels/${target.id}/mappings`),
        { credentials: "same-origin", cache: "no-store" },
      );
      const payload = (await response.json().catch(() => null)) as {
        data?: ChannelMapping[];
        message?: string;
      } | null;
      if (!response.ok || !payload?.data)
        throw new Error(adminErrorMessage(response, payload, "映射加载失败"));
      setItems(payload.data);
    } catch (value) {
      setError(value instanceof Error ? value.message : "映射加载失败");
    } finally {
      setLoading(false);
    }
  }, [target]);
  useEffect(() => {
    if (target) void load();
  }, [target, load]);
  return (
    <>
      <Dialog.Root open={target !== null} onOpenChange={onOpenChange}>
        <Dialog.Portal>
          <Dialog.Overlay className="dialog-overlay" />
          <Dialog.Content
            className="dialog-content mappings-dialog"
            aria-describedby="mappings-description"
          >
            <DialogHeading
              title={`${target?.name ?? "渠道"} · 模型映射`}
              description="已有模型新增渠道只需映射，复用 Business 价格；全新模型在此填写一次价格。配置保存、同步与真实推理验证分别查看。"
            />
            <div className="mapping-toolbar">
              <button
                className="button button--quiet"
                type="button"
                onClick={() => void load()}
              >
                <RefreshCw className={loading ? "spin" : ""} />
                刷新
              </button>
              {role === "admin" && <button className="button button--primary" type="button" onClick={() => setQuickOpen(true)}>添加模型</button>}
            </div>
            <ErrorSummary message={error} />
            {notice && <p role="status">{notice}</p>}
            {loading ? (
              <div className="table-message">
                <LoaderCircle className="spin" />
                加载映射
              </div>
            ) : (
              <div className="mapping-list">
                {items.length === 0 ? (
                  <p>暂无模型映射</p>
                ) : (
                  items.map((item) => {
                    const contract = imageContractSchema.safeParse(item.verification_evidence?.image_contract).data;
                    return (
                    <article key={item.id}>
                      <div>
                        <strong>{item.model}</strong>
                        <code>→ {item.upstream_model}</code>
                        <small>
                          优先级 {item.priority} · 权重 {item.weight} · 成本倍率{" "}
                          {item.cost_ratio}
                        </small>
                        {contract && <small>
                          合同 {contract.state === "confirmed" ? "已确认" : "待确认"}
                          {item.model_state && ` · 模型 ${item.model_state}`}
                          {item.serving !== undefined && ` · Serving ${item.serving ? "开启" : "关闭"}`}
                        </small>}
                      </div>
                      <div>
                        <span
                          className={`status-badge status-badge--${item.status}`}
                        >
                          {item.status === "active" ? "启用" : "停用"}
                        </span>
                        <div className="drift-state">
                          <span>D{item.desired_version}</span>
                          <i />
                          <span>S{item.synced_version ?? "—"}</span>
                        </div>
                        <OutboxState value={item.outbox} converged={item.synced_version === item.desired_version} />
                        {role === "admin" && contract?.state === "planned" && (
                          <button className="button button--quiet" type="button" onClick={() => setReview(item)}>
                            审核图片合同
                          </button>
                        )}
                        {role === "admin" && (
                          <button
                            className="icon-button"
                            type="button"
                            aria-label={`编辑 ${item.model}`}
                            onClick={() => setEditor(item)}
                          >
                            <PencilLine />
                          </button>
                        )}
                      </div>
                    </article>
                    );
                  })
                )}
              </div>
            )}
          </Dialog.Content>
        </Dialog.Portal>
      </Dialog.Root>
      <MappingEditor
        channel={target}
        target={editor}
        onOpenChange={(open) => {
          if (!open) setEditor(null);
        }}
        onSaved={() => {
          setNotice("映射配置已保存，复用已有模型价格；同步状态请刷新查看。真实推理尚未验证。");
          setEditor(null);
          void load();
          onChanged();
        }}
      />
      {target && review && (
        <ImageContractReview
          key={review.id} channel={target} mapping={review}
          onClose={() => setReview(null)}
          onSaved={() => {
            setReview(null);
            setNotice("图片合同已确认，模型已启用。Mirror 同步已排队，Serving 已关闭。");
            void load();
            onChanged();
          }}
        />
      )}
      {quickOpen && target && <UnifiedOnboarding open initialChannel={target} modelOnly onOpenChange={setQuickOpen} onSaved={() => { void load(); onChanged(); }} />}
    </>
  );
}

function ImageContractReview({ channel, mapping, onClose, onSaved }: {
  channel: AdminChannel;
  mapping: ChannelMapping;
  onClose: () => void;
  onSaved: () => void;
}) {
  const contract = imageContractSchema.safeParse(mapping.verification_evidence?.image_contract).data;
  const capabilities = imageCapabilitiesSchema.safeParse(mapping.verification_evidence?.image_capabilities).data;
  const revision = mapping.verification_evidence?.pricing_revision ?? 1;
  const [verified, setVerified] = useState(false);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const attempt = useRef<{ body: string; key: string } | null>(null);
  const credential = channel.credential;
  const canReview = contract?.state === "planned" && capabilities && typeof revision === "number" &&
    credential && contract.credential_fingerprint === credential.secret_fingerprint &&
    contract.supplier === channel.provider && contract.base_url === channel.base_url &&
    contract.channel_id === channel.id && contract.upstream_model === mapping.upstream_model;

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!canReview || !verified || pending) return;
    const form = new FormData(event.currentTarget);
    const body = JSON.stringify({
      model: mapping.model,
      expected_version: mapping.desired_version,
      expected_pricing_revision: revision,
      expected_channel_version: channel.desired_version,
      expected_credential_version: credential.version,
      procurement_price: form.get("procurement_price"),
      price_source: contract.price_source,
      rules_source: form.get("rules_source"),
      capability_source: form.get("capability_source"),
      contract_version: form.get("contract_version"),
      effective_from: contract.effective_from,
      all_allowed_sizes_confirmed: form.get("same_price") === "on",
      reason: form.get("reason"),
    });
    if (attempt.current?.body !== body) attempt.current = { body, key: clientIdempotencyKey() };
    setPending(true);
    setError(null);
    try {
      const response = await fetch(adminPath(`/api/channels/${channel.id}/mappings/${mapping.id}`), {
        method: "POST",
        credentials: "same-origin",
        headers: { "content-type": "application/json", "x-idempotency-key": attempt.current.key },
        body,
      });
      const payload = (await response.json().catch(() => null)) as { message?: string } | null;
      if (!response.ok) throw new Error(adminErrorMessage(response, payload, "图片确认失败"));
      onSaved();
    } catch (value) {
      setError(value instanceof Error ? value.message : "图片确认失败");
    } finally {
      setPending(false);
    }
  }

  return (
    <Dialog.Root open onOpenChange={(open) => { if (!open) onClose(); }}>
      <Dialog.Portal>
        <Dialog.Overlay className="dialog-overlay" />
        <Dialog.Content className="dialog-content model-editor mapping-editor">
          <DialogHeading title={`审核 ${mapping.model}`} description="确认后提交 Mirror 同步。Serving 仍需在模型管理中单独开启。" />
          {canReview ? (
            <form className="editor-form" onSubmit={submit}>
              <ErrorSummary message={error} />
              <dl>
                <dt>供应商及模型</dt><dd>{contract.supplier} · {contract.upstream_model}</dd>
                <dt>渠道及凭据指纹</dt><dd>{contract.base_url} · <code>{credential.secret_fingerprint}</code></dd>
                <dt>协议及尺寸</dt><dd>{capabilities.request_profile} · {capabilities.allowed_sizes.join(", ") || capabilities.default_size || "供应商默认"}</dd>
                <dt>采购单价来源</dt><dd>{contract.price_source}</dd>
                <dt>合同生效时间</dt><dd>{contract.effective_from}</dd>
              </dl>
              <div className="form-grid">
                <Field label="核对采购单价（元 / 张）"><input name="procurement_price" inputMode="decimal" required /></Field>
                <Field label="合同版本"><input name="contract_version" defaultValue={contract.contract_version} maxLength={100} required /></Field>
                <Field label="同价规则来源" wide><input name="rules_source" defaultValue={contract.rules_source} maxLength={500} required /></Field>
                <Field label="模型尺寸规则来源" wide><input name="capability_source" defaultValue={capabilities.rules_source} maxLength={500} required /></Field>
                <Field label="审核原因" wide><input name="reason" minLength={2} maxLength={500} required /></Field>
              </div>
              <label><input name="same_price" type="checkbox" required /> 已核对本账户、模型和所有列出的尺寸均适用该单价</label>
              <Security verified={verified} onVerified={() => { setVerified(true); setError(null); }} />
              <DialogActions pending={pending} label="确认合同并提交同步" />
            </form>
          ) : <ErrorSummary message="候选证据与当前渠道身份不一致，或缺少价格修订，请重新核对配置。" />}
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}

function MappingEditor({
  channel,
  target,
  onOpenChange,
  onSaved,
}: {
  channel: AdminChannel | null;
  target: ChannelMapping | null;
  onOpenChange: (open: boolean) => void;
  onSaved: () => void;
}) {
  const editing = target;
  const [draft, setDraft] = useState<MappingDraft>(blankMapping);
  const [verified, setVerified] = useState(false);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  useEffect(() => {
    if (!target) return;
    setDraft(
      editing
        ? {
            model: editing.model,
            upstream_model: editing.upstream_model,
            priority: String(editing.priority),
            weight: String(editing.weight),
            cost_ratio: editing.cost_ratio,
            status: editing.status,
            verification_evidence: JSON.stringify(
              editing.verification_evidence ?? {},
              null,
              2,
            ),
            reason: "",
          }
        : {
            ...blankMapping,
            priority: String(channel?.default_priority ?? 100),
            weight: String(channel?.default_weight ?? 1),
          },
    );
    setVerified(false);
    setError(null);
  }, [target, editing, channel]);
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!channel || !editing || !verified) {
      setError("请先完成敏感操作验证");
      return;
    }
    setPending(true);
    setError(null);
    try {
      const body = {
        channel_id: channel.id,
        model: draft.model,
        upstream_model: draft.upstream_model,
        priority: Number(draft.priority),
        weight: Number(draft.weight),
        cost_ratio: draft.cost_ratio,
        status: draft.status,
        verification_evidence: JSON.parse(draft.verification_evidence),
        reason: draft.reason,
        expected_version: editing.desired_version,
      };
      const response = await fetch(
        adminPath(`/api/channels/${channel.id}/mappings/${editing.id}`),
        {
          method: "PATCH",
          credentials: "same-origin",
          headers: {
            "content-type": "application/json",
            "x-idempotency-key": clientIdempotencyKey(),
          },
          body: JSON.stringify(body),
        },
      );
      const payload = (await response.json().catch(() => null)) as {
        message?: string;
      } | null;
      if (!response.ok) throw new Error(adminErrorMessage(response, payload, "映射保存失败"));
      onSaved();
    } catch (value) {
      setError(value instanceof Error ? value.message : "映射保存失败");
    } finally {
      setPending(false);
    }
  }
  return (
    <Dialog.Root open={target !== null} onOpenChange={onOpenChange}>
      <Dialog.Portal>
        <Dialog.Overlay className="dialog-overlay" />
        <Dialog.Content
          className="dialog-content model-editor mapping-editor"
          aria-describedby="mapping-description"
        >
          <DialogHeading
            title={editing ? `编辑 ${editing.model}` : "新增模型映射"}
            description="公开模型别名与上游模型名保持分离；同一版本只允许一个写入成功。"
          />
          <form className="editor-form" onSubmit={submit}>
            <ErrorSummary message={error} />
            <div className="form-grid">
              <Field label="公开模型别名">
                <input
                  value={draft.model}
                  maxLength={100}
                  required
                  onChange={(e) =>
                    setDraft({ ...draft, model: e.target.value })
                  }
                />
              </Field>
              <UpstreamModelField channelID={channel?.id ?? ""} value={draft.upstream_model} onChange={(upstream_model) => setDraft({ ...draft, upstream_model })} />
              <Field label="优先级">
                <input
                  type="number"
                  min="0"
                  value={draft.priority}
                  required
                  onChange={(e) =>
                    setDraft({ ...draft, priority: e.target.value })
                  }
                />
              </Field>
              <Field label="权重">
                <input
                  type="number"
                  min="1"
                  value={draft.weight}
                  required
                  onChange={(e) =>
                    setDraft({ ...draft, weight: e.target.value })
                  }
                />
              </Field>
              <Field label="成本倍率">
                <input
                  inputMode="decimal"
                  value={draft.cost_ratio}
                  required
                  onChange={(e) =>
                    setDraft({ ...draft, cost_ratio: e.target.value })
                  }
                />
              </Field>
              <Field label="状态">
                <select
                  value={draft.status}
                  onChange={(e) =>
                    setDraft({
                      ...draft,
                      status: e.target.value as ChannelStatus,
                    })
                  }
                >
                  <option value="active">启用</option>
                  <option value="disabled">停用</option>
                </select>
              </Field>
              <Field label="变更原因" wide>
                <input
                  value={draft.reason}
                  minLength={2}
                  maxLength={500}
                  required
                  onChange={(e) =>
                    setDraft({ ...draft, reason: e.target.value })
                  }
                />
              </Field>
              <Field label="验证证据 JSON" wide>
                <textarea
                  rows={4}
                  value={draft.verification_evidence}
                  required
                  onChange={(e) =>
                    setDraft({
                      ...draft,
                      verification_evidence: e.target.value,
                    })
                  }
                />
              </Field>
            </div>
            <Security
              verified={verified}
              onVerified={() => {
                setVerified(true);
                setError(null);
              }}
            />
            <DialogActions
              pending={pending}
              label={editing ? "保存映射" : "创建映射"}
            />
          </form>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
