"use client";

import { useId, useRef, useState } from "react";
import { adminPath } from "@/lib/paths";
import { adminErrorMessage } from "@/lib/admin-error";

export function UpstreamModelField({ channelID, value, onChange }: { channelID: string; value: string; onChange: (value: string) => void }) {
  const id = useId();
  const currentChannel = useRef(channelID);
  currentChannel.current = channelID;
  const [result, setResult] = useState<{ channel: string; models: string[]; error?: string }>({ channel: "", models: [] });
  const [loading, setLoading] = useState(false);
  async function loadModels() {
    const channel = channelID;
    setLoading(true);
    try {
      const response = await fetch(adminPath(`/api/channels/${encodeURIComponent(channel)}/models`), { credentials: "same-origin", cache: "no-store" });
      const payload = await response.json().catch(() => null) as { data?: string[]; message?: string } | null;
      if (!response.ok || !Array.isArray(payload?.data) || !payload.data.every((model) => typeof model === "string")) {
        throw new Error(adminErrorMessage(response, payload, "无法读取上游模型列表；可继续手动填写模型 ID"));
      }
      if (currentChannel.current === channel) setResult({ channel, models: payload.data });
    } catch (error) {
      if (currentChannel.current === channel) setResult({ channel, models: [], error: error instanceof Error ? error.message : "读取模型列表失败" });
    } finally { setLoading(false); }
  }
  const visible = result.channel === channelID ? result : null;
  return <div className="field">
    <label htmlFor={id}>上游模型名</label>
    <input id={id} list={`${id}-models`} value={value} onChange={(event) => onChange(event.target.value)} required maxLength={150} placeholder="手动填写供应商模型 ID" aria-describedby={`${id}-help`} />
    <datalist id={`${id}-models`}>{visible?.models.map((model) => <option key={model} value={model} />)}</datalist>
    <button type="button" className="button button--quiet" disabled={!channelID || loading} onClick={() => void loadModels()}>{loading ? "正在读取…" : "读取上游模型列表"}</button>
    <small id={`${id}-help`}>手动填写供应商模型 ID 即可；读取列表仅为可选辅助。保存配置或读取列表成功均不代表真实推理已验证。</small>
    {visible?.error && <small role="alert">{visible.error}</small>}
    {visible && !visible.error && visible.models.length === 0 && <small role="status">上游未返回模型。</small>}
  </div>;
}
