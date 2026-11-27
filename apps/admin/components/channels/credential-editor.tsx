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
import type { AdminChannel } from "@/lib/channel-types";
import { clientIdempotencyKey } from "@/lib/client-idempotency";
import { adminPath } from "@/lib/paths";
export function CredentialEditor({
  target,
  onOpenChange,
  onSaved,
}: {
  target: AdminChannel | null;
  onOpenChange: (open: boolean) => void;
  onSaved: () => void;
}) {
  const [credential, setCredential] = useState("");
  const [reason, setReason] = useState("");
  const [verified, setVerified] = useState(false);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  useEffect(() => {
    if (target) {
      setCredential("");
      setReason("");
      setVerified(false);
      setError(null);
    }
  }, [target]);
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!target || !verified) {
      setError("请先完成敏感操作验证");
      return;
    }
    setPending(true);
    setError(null);
    try {
      const response = await fetch(
        adminPath(`/api/channels/${target.id}/credential`),
        {
          method: "PUT",
          credentials: "same-origin",
          headers: {
            "content-type": "application/json",
            "x-idempotency-key": clientIdempotencyKey(),
          },
          body: JSON.stringify({
            credential,
            expected_version: target.credential?.version ?? 0,
            reason,
          }),
        },
      );
      const payload = (await response.json().catch(() => null)) as {
        message?: string;
      } | null;
      if (!response.ok) throw new Error(adminErrorMessage(response, payload, "凭据轮换失败"));
      onSaved();
    } catch (value) {
      setError(value instanceof Error ? value.message : "凭据轮换失败");
    } finally {
      setPending(false);
    }
  }
  return (
    <Dialog.Root open={target !== null} onOpenChange={onOpenChange}>
      <Dialog.Portal>
        <Dialog.Overlay className="dialog-overlay" />
        <Dialog.Content
          className="dialog-content credential-dialog"
          aria-describedby="credential-description"
        >
          <DialogHeading
            title={`轮换 ${target?.name ?? "渠道"} 凭据`}
            description="新凭据只在本次请求内提交；页面不会读取、显示或保留旧凭据。"
          />
          <form method="post" className="editor-form" onSubmit={submit}>
            <ErrorSummary message={error} />
            <Field label="新凭据">
              <input
                type="password"
                autoComplete="new-password"
                value={credential}
                maxLength={8192}
                required
                onChange={(e) => setCredential(e.target.value)}
              />
            </Field>
            <Field label="变更原因">
              <input
                value={reason}
                minLength={2}
                maxLength={500}
                required
                onChange={(e) => setReason(e.target.value)}
              />
            </Field>
            <Security
              verified={verified}
              onVerified={() => {
                setVerified(true);
                setError(null);
              }}
            />
            <DialogActions pending={pending} label="安全轮换" />
          </form>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
