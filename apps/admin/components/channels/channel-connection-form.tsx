"use client";
import type { ReactNode } from "react";
import { Field } from "@/components/channels/editor-parts";

// Single credential is the default. Batch import is an opt-in advanced path.
export function ChannelConnectionForm({
  name, onNameChange, credential, onCredentialChange,
  batchMode, onBatchModeChange, batchText, onBatchTextChange,
  hidden, disabled, apiAddress,
}: {
  name: string; onNameChange: (value: string) => void;
  credential: string; onCredentialChange: (value: string) => void;
  batchMode: boolean; onBatchModeChange: (value: boolean) => void;
  batchText: string; onBatchTextChange: (value: string) => void;
  hidden: boolean; disabled: boolean;
  apiAddress?: ReactNode;
}) {
  const batchToggle = <label className="checkbox-field">
    <input type="checkbox" checked={batchMode} onChange={event => onBatchModeChange(event.target.checked)} disabled={disabled} />
    高级：批量导入渠道
  </label>;
  return <>
    {!apiAddress && batchToggle}
    {!hidden && (batchMode ?
      <Field label="账号别名 | Key（每行一个独立渠道，最多100行）">
        <textarea value={batchText} autoComplete="off" spellCheck={false} onChange={event => onBatchTextChange(event.target.value)} />
      </Field> :
      <div className="form-grid">
        <Field label="渠道名称">
          <input value={name} onChange={event => onNameChange(event.target.value)} autoComplete="off" maxLength={100} />
        </Field>
        {apiAddress}
        <Field label="API Key">
          <input type="password" value={credential} onChange={event => onCredentialChange(event.target.value)} autoComplete="off" spellCheck={false} />
        </Field>
      </div>
    )}
    {apiAddress && <>
      {batchMode && apiAddress}
      <details open={batchMode || undefined}><summary>高级设置</summary>{batchToggle}</details>
    </>}
  </>;
}
