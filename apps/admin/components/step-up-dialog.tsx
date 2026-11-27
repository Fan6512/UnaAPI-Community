"use client";

import * as Dialog from "@radix-ui/react-dialog";
import { FormEvent, useState } from "react";
import { LoaderCircle, ShieldCheck, X } from "lucide-react";
import { ErrorSummary } from "@/components/error-summary";
import { clientIdempotencyKey } from "@/lib/client-idempotency";
import { adminPath } from "@/lib/paths";

export function StepUpDialog({ triggerLabel = "验证敏感操作", onVerified }: { triggerLabel?: string; onVerified?: () => void }) {
  const [open, setOpen] = useState(false);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setPending(true);
    setError(null);
    const code = new FormData(event.currentTarget).get("code");
    try {
      const response = await fetch(adminPath("/api/auth/step-up"), {
        method: "POST",
        credentials: "same-origin",
        headers: { "content-type": "application/json", "x-idempotency-key": clientIdempotencyKey() },
        body: JSON.stringify({ code }),
      });
      const payload = await response.json().catch(() => ({ message: "管理服务返回了无效响应" }));
      if (!response.ok) throw new Error(payload.message || "验证失败");
      setOpen(false);
      onVerified?.();
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : "验证失败");
    } finally {
      setPending(false);
    }
  }
  return (
    <Dialog.Root open={open} onOpenChange={(value) => { setOpen(value); if (!value) setError(null); }}>
      <Dialog.Trigger asChild><button className="button button--quiet" type="button"><ShieldCheck aria-hidden="true" />{triggerLabel}</button></Dialog.Trigger>
      <Dialog.Portal>
        <Dialog.Overlay className="dialog-overlay" />
        <Dialog.Content className="dialog-content" aria-describedby="step-up-description">
          <div className="dialog-heading"><div><Dialog.Title>重新验证身份</Dialog.Title><Dialog.Description id="step-up-description">敏感写操作要求最近 5 分钟内完成动态口令验证。</Dialog.Description></div><Dialog.Close className="icon-button" aria-label="关闭"><X /></Dialog.Close></div>
          <form method="post" className="auth-form auth-form--compact" onSubmit={submit}>
            <ErrorSummary message={error} />
            <label>6 位动态口令<input name="code" inputMode="numeric" autoComplete="one-time-code" pattern="[0-9]{6}" maxLength={6} required autoFocus /></label>
            <button className="button button--primary" disabled={pending} type="submit">{pending ? <LoaderCircle className="spin" /> : <ShieldCheck />}确认验证</button>
          </form>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
