"use client";

import * as Dialog from "@radix-ui/react-dialog";
import type { ReactNode } from "react";
import { LoaderCircle, ShieldCheck, X } from "lucide-react";
import { StepUpDialog } from "@/components/step-up-dialog";

export function DialogHeading({
  title,
  description,
}: {
  title: string;
  description: string;
}) {
  return (
    <div className="dialog-heading">
      <div>
        <Dialog.Title>{title}</Dialog.Title>
        <Dialog.Description>{description}</Dialog.Description>
      </div>
      <Dialog.Close className="icon-button" aria-label="关闭">
        <X />
      </Dialog.Close>
    </div>
  );
}

export function Field({
  label,
  wide = false,
  children,
}: {
  label: string;
  wide?: boolean;
  children: ReactNode;
}) {
  return (
    <label className={`field ${wide ? "field--wide" : ""}`}>
      <span>{label}</span>
      {children}
    </label>
  );
}

export function Security({
  verified,
  onVerified,
}: {
  verified: boolean;
  onVerified: () => void;
}) {
  return (
    <div className="editor-security">
      <div>
        <ShieldCheck />
        <span>
          {verified ? "管理员身份验证已完成" : "管理员身份验证（6 位动态验证码）"}
        </span>
      </div>
      <StepUpDialog
        triggerLabel={verified ? "重新验证" : "验证写入权限"}
        onVerified={onVerified}
      />
    </div>
  );
}

export function DialogActions({
  pending,
  label,
}: {
  pending: boolean;
  label: string;
}) {
  return (
    <div className="button-row">
      <Dialog.Close className="button button--quiet" type="button">
        取消
      </Dialog.Close>
      <button
        className="button button--primary"
        type="submit"
        disabled={pending}
      >
        {pending ? <LoaderCircle className="spin" /> : <ShieldCheck />}
        {label}
      </button>
    </div>
  );
}
