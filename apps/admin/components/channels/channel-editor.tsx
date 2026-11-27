"use client";

import { adminErrorMessage } from "@/lib/admin-error";

import * as Dialog from "@radix-ui/react-dialog";
import { FormEvent, useEffect, useState } from "react";
import { ErrorSummary } from "@/components/error-summary";
import {
  DialogActions,
  DialogHeading,
  Field,
  Security,
} from "@/components/channels/editor-parts";
import type { AdminChannel, ChannelStatus } from "@/lib/channel-types";
import { clientIdempotencyKey } from "@/lib/client-idempotency";
import { adminPath } from "@/lib/paths";

type ChannelDraft = {
  name: string;
  provider: string;
  adapter_type: "openai-compatible";
  base_url: string;
  region: string;
  settings: string;
  default_priority: string;
  default_weight: string;
  status: ChannelStatus;
  reason: string;
};
const blankChannel: ChannelDraft = {
  name: "",
  provider: "",
  adapter_type: "openai-compatible",
  base_url: "https://",
  region: "",
  settings: '{"group":"default"}',
  default_priority: "100",
  default_weight: "1",
  status: "active",
  reason: "",
};
export function ChannelEditor({
  target,
  onOpenChange,
  onSaved,
}: {
  target: AdminChannel | null;
  onOpenChange: (open: boolean) => void;
  onSaved: (channel?: AdminChannel) => void;
}) {
  const editing = target;
  const [draft, setDraft] = useState<ChannelDraft>(blankChannel);
  const [verified, setVerified] = useState(false);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  useEffect(() => {
    if (!target) return;
    setDraft(
      editing
        ? {
            name: editing.name,
            provider: editing.provider,
            adapter_type: "openai-compatible",
            base_url: editing.base_url,
            region: editing.region,
            settings: JSON.stringify(editing.settings, null, 2),
            default_priority: String(editing.default_priority),
            default_weight: String(editing.default_weight),
            status: editing.status,
            reason: "",
          }
        : { ...blankChannel },
    );
    setVerified(false);
    setError(null);
  }, [target, editing]);
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!verified || !editing) {
      setError("请先完成敏感操作验证");
      return;
    }
    setPending(true);
    setError(null);
    try {
      if (/\/v1(?:\/chat\/completions|\/models)\/?$/.test(new URL(draft.base_url).pathname)) {
        throw new Error("Base URL 请填写 API 根地址，不要包含 /v1/chat/completions 或 /v1/models");
      }
      const settings = JSON.parse(draft.settings);
      const body = {
        name: draft.name,
        provider: draft.provider,
        adapter_type: draft.adapter_type,
        base_url: draft.base_url,
        region: draft.region,
        settings,
        default_priority: Number(draft.default_priority),
        default_weight: Number(draft.default_weight),
        status: draft.status,
        reason: draft.reason,
        expected_version: editing.desired_version,
      };
      const response = await fetch(
        adminPath(`/api/channels/${editing.id}`),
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
        data?: AdminChannel;
      } | null;
      if (!response.ok) {
        throw new Error(adminErrorMessage(response, payload, "渠道保存失败"));
      }
      onSaved(payload?.data);
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : "渠道保存失败");
    } finally {
      setPending(false);
    }
  }
  return (
    <Dialog.Root open={target !== null} onOpenChange={open => { if (!pending) onOpenChange(open); }}>
      <Dialog.Portal>
        <Dialog.Overlay className="dialog-overlay" />
        <Dialog.Content
          className="dialog-content model-editor channel-editor"
          aria-describedby="channel-editor-description"
        >
          <DialogHeading
            title={editing ? `编辑 ${editing.name}` : "新增上游渠道"}
            description="非敏感配置由 Business API 统一拥有；凭据只写入加密信封，不会在保存后回显。"
          />
          <form className="editor-form" onSubmit={submit}>
            <ErrorSummary message={error} />
            <fieldset className="form-grid" disabled={pending}>
              <Field label="渠道名称">
                <input
                  value={draft.name}
                  maxLength={100}
                  required
                  onChange={(e) => setDraft({ ...draft, name: e.target.value })}
                />
              </Field>
              <Field label="服务商标识">
                <input
                  value={draft.provider}
                  maxLength={50}
                  required
                  placeholder="cmcc"
                  onChange={(e) =>
                    setDraft({ ...draft, provider: e.target.value })
                  }
                />
              </Field>
              <><Field label="适配器">
                <select
                  value={draft.adapter_type}
                  onChange={(e) =>
                    setDraft({
                      ...draft,
                      adapter_type: e.target.value as "openai-compatible",
                    })
                  }
                >
                  <option value="openai-compatible">OpenAI Compatible</option>
                </select>
              </Field>
              <Field label="区域">
                <input
                  value={draft.region}
                  maxLength={100}
                  placeholder="cn-north"
                  onChange={(e) =>
                    setDraft({ ...draft, region: e.target.value })
                  }
                />
              </Field></>
              <Field label="Base URL（API 根地址）" wide>
                <input
                  type="url"
                  placeholder="https://api.example.com"
                  value={draft.base_url}
                  maxLength={500}
                  required
                  onChange={(e) =>
                    setDraft({ ...draft, base_url: e.target.value })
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
              <Field label="变更原因">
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
            </fieldset>
            <details className="channel-advanced"><summary>高级设置：路由与适配器</summary><div className="form-grid">
              <Field label="默认优先级">
                <input
                  type="number"
                  min="0"
                  value={draft.default_priority}
                  required
                  onChange={(e) =>
                    setDraft({ ...draft, default_priority: e.target.value })
                  }
                />
              </Field>
              <Field label="默认权重">
                <input
                  type="number"
                  min="1"
                  value={draft.default_weight}
                  required
                  onChange={(e) =>
                    setDraft({ ...draft, default_weight: e.target.value })
                  }
                />
              </Field>
              <Field label="适配器设置 JSON" wide>
                <textarea
                  rows={5}
                  value={draft.settings}
                  required
                  onChange={(e) =>
                    setDraft({ ...draft, settings: e.target.value })
                  }
                />
              </Field>
            </div></details>
            <Security
              verified={verified}
              onVerified={() => {
                setVerified(true);
                setError(null);
              }}
            />
            <DialogActions
              pending={pending}
              label="保存渠道"
            />
          </form>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
