"use client";

import { FormEvent, useState } from "react";
import { ArrowRight, Play } from "lucide-react";

type PlaygroundModel = {
  model: string;
  display_name: string;
};

export function PlaygroundShell({
  models,
  initialModel,
  initialError = "",
}: {
  models: PlaygroundModel[];
  initialModel: string;
  initialError?: string;
}) {
  const [apiKey, setAPIKey] = useState("");
  const [model, setModel] = useState(initialModel);
  const [prompt, setPrompt] = useState("");
  const [answer, setAnswer] = useState("");
  const [error, setError] = useState(initialError);
  const [pending, setPending] = useState(false);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setPending(true);
    setError("");
    setAnswer("");
    try {
      const response = await fetch("/api/playground/chat", {
        method: "POST",
        credentials: "same-origin",
        headers: { "content-type": "application/json" },
        referrerPolicy: "no-referrer",
        cache: "no-store",
        body: JSON.stringify({ api_key: apiKey, model, prompt }),
      });
      const payload: unknown = await response.json().catch(() => null);
      if (!response.ok) throw new Error(readMessage(payload, "请求暂时无法完成，请稍后重试。"));
      const text = readText(payload);
      if (text === null) throw new Error("响应格式不正确，请稍后重试。");
      setAnswer(text);
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : "请求暂时无法完成，请稍后重试。");
    } finally {
      setPending(false);
    }
  }

  const unavailable = models.length === 0;
  return (
    <section className="playground-shell">
      <div className="playground-heading">
        <div><span className="eyebrow">PLAYGROUND</span><h1>在线调试</h1><p>第一版仅支持登录后、非流式文本请求。API Key 只随本次请求发送，不会写入浏览器存储。</p></div>
        <a className="text-link" href="/docs/getting-started">查看接入文档 <ArrowRight aria-hidden="true" /></a>
      </div>

      <div className="playground-grid">
        <form className="playground-form panel" onSubmit={submit}>
          <label>API Key<input type="password" autoComplete="off" value={apiKey} onChange={(event) => setAPIKey(event.target.value)} placeholder="输入本次调用使用的 API Key" maxLength={4096} required /></label>
          <label>模型<select value={model} onChange={(event) => setModel(event.target.value)} disabled={unavailable} required>{unavailable ? <option value="">暂无可在线测试模型</option> : models.map((item) => <option value={item.model} key={item.model}>{item.display_name} · {item.model}</option>)}</select></label>
          <label>提示词<textarea value={prompt} onChange={(event) => setPrompt(event.target.value)} placeholder="输入要发送给模型的文本" maxLength={20000} rows={10} required /></label>
          {error && <p className="form-error" role="alert">{error}</p>}
          <button className="button button--dark" type="submit" disabled={pending || unavailable}>{pending ? "正在请求…" : "发送请求"}</button>
        </form>

        <article className="playground-output panel" aria-live="polite">
          <div className="panel__heading"><div><span>模型回复</span><small>NON-STREAMING TEXT</small></div></div>
          {answer ? <pre>{answer}</pre> : <div className="playground-empty"><span><Play size={26} strokeWidth={1.6} aria-hidden /></span><p>{unavailable ? "当前没有可在线测试的已启用模型。" : "模型回复会显示在这里。"}</p></div>}
        </article>
      </div>
    </section>
  );
}

function readText(payload: unknown): string | null {
  if (!payload || typeof payload !== "object") return null;
  const text = (payload as { text?: unknown }).text;
  return typeof text === "string" ? text : null;
}

function readMessage(payload: unknown, fallback: string): string {
  if (!payload || typeof payload !== "object") return fallback;
  const message = (payload as { message?: unknown }).message;
  return typeof message === "string" && message.length <= 200 ? message : fallback;
}
