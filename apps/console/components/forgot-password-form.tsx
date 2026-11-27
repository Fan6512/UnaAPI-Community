"use client";

import Link from "next/link";
import { FormEvent, useState } from "react";
import { ArrowRight } from "lucide-react";

export function ForgotPasswordForm() {
  const [error, setError] = useState("");
  const [message, setMessage] = useState("");
  const [pending, setPending] = useState(false);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setError("");
    setMessage("");
    setPending(true);
    const form = new FormData(event.currentTarget);
    try {
      const response = await fetch("/api/auth/forgot-password", {
        method: "POST",
        headers: { "content-type": "application/json" },
        body: JSON.stringify({ email: form.get("email") }),
      });
      const payload = await response.json();
      if (!response.ok) throw new Error(payload.message || "请求失败，请稍后重试");
      setMessage(payload.message || "如果该邮箱已注册，重置邮件将很快送达");
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "请求失败，请稍后重试");
    } finally {
      setPending(false);
    }
  }

  return (
    <form className="auth-form" onSubmit={submit}>
      <label>邮箱地址<input name="email" type="email" autoComplete="email" placeholder="name@company.com" required /></label>
      <p className="form-hint">为保护账号安全，无论邮箱是否注册，页面都会显示相同结果。</p>
      {error && <p className="form-error" role="alert">{error}</p>}
      {message && <p className="form-success" role="status">{message}</p>}
      <button className="button button--dark" disabled={pending}>{pending ? "正在提交…" : "发送重置邮件"}<ArrowRight size={14} strokeWidth={2.2} aria-hidden /></button>
      <p className="form-switch"><Link href="/login">返回登录</Link></p>
    </form>
  );
}
