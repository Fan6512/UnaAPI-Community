"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import { FormEvent, useState } from "react";
import { ArrowRight } from "lucide-react";

export function ResetPasswordForm({ token }: { token: string }) {
  const router = useRouter();
  const [error, setError] = useState(token ? "" : "重置链接缺少令牌，请重新申请");
  const [pending, setPending] = useState(false);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!token) return;
    setError("");
    const form = new FormData(event.currentTarget);
    if (form.get("new_password") !== form.get("confirm_password")) {
      setError("两次输入的密码不一致");
      return;
    }
    setPending(true);
    try {
      const response = await fetch("/api/auth/reset-password", {
        method: "POST",
        headers: { "content-type": "application/json" },
        body: JSON.stringify({ token, new_password: form.get("new_password") }),
      });
      const payload = await response.json();
      if (!response.ok) throw new Error(payload.message || "密码重置失败，请重新申请");
      router.replace("/login");
      router.refresh();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "密码重置失败，请重新申请");
    } finally {
      setPending(false);
    }
  }

  return (
    <form className="auth-form" onSubmit={submit}>
      <label>新密码<input name="new_password" type="password" autoComplete="new-password" placeholder="至少 8 位，包含字母和数字" minLength={8} required /></label>
      <label>确认新密码<input name="confirm_password" type="password" autoComplete="new-password" placeholder="再次输入新密码" minLength={8} required /></label>
      {error && <p className="form-error" role="alert">{error}</p>}
      <button className="button button--dark" disabled={pending || !token}>{pending ? "正在重置…" : "重置密码"}<ArrowRight size={14} strokeWidth={2.2} aria-hidden /></button>
      <p className="form-switch">链接无效或已过期？<Link href="/forgot-password">重新申请</Link></p>
    </form>
  );
}
