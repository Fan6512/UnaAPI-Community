"use client";

import { FormEvent, useState } from "react";
import { ArrowRight } from "lucide-react";
import type { AuthUser } from "@/lib/auth-proxy";

export function AccountSettings({ user }: { user: AuthUser }) {
  const [error, setError] = useState("");
  const [pending, setPending] = useState(false);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setError("");
    const form = new FormData(event.currentTarget);
    const currentPassword = String(form.get("current_password") ?? "");
    const newPassword = String(form.get("new_password") ?? "");
    const confirmation = String(form.get("confirmation") ?? "");
    if (newPassword !== confirmation) {
      setError("两次输入的新密码不一致");
      return;
    }
    if (newPassword === currentPassword) {
      setError("新密码不能与当前密码相同");
      return;
    }
    setPending(true);
    try {
      const response = await fetch("/api/account/password", {
        method: "PATCH",
        headers: { "content-type": "application/json" },
        body: JSON.stringify({ current_password: currentPassword, new_password: newPassword }),
      });
      const payload = await response.json().catch(() => ({})) as { message?: unknown };
      if (response.status === 401) {
        window.location.assign("/api/auth/session?return=/console/account");
        return;
      }
      if (!response.ok) throw new Error(typeof payload.message === "string" ? payload.message : "密码修改失败，请稍后重试");
      window.location.assign("/login?password_changed=1");
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "密码修改失败，请稍后重试");
      setPending(false);
    }
  }

  return <div className="account-settings">
    <div className="account-heading">
      <div><span className="eyebrow">ACCOUNT SECURITY</span><h1>账户设置</h1><p>查看账户资料并维护登录密码。敏感操作完成后，所有旧登录状态都会失效。</p></div>
    </div>
    <section className="panel account-profile">
      <div className="panel__heading"><div><span>账户资料</span><small>PROFILE</small></div><small>只读信息</small></div>
      <dl>
        <div><dt>邮箱地址</dt><dd>{user.email}</dd></div>
        <div><dt>邮箱验证</dt><dd><span className={user.email_verified_at ? "status-pill active" : "status-pill revoked"}>{user.email_verified_at ? "已验证" : "未验证"}</span></dd></div>
        <div><dt>账号状态</dt><dd>{statusLabel(user.status)}</dd></div>
        <div><dt>创建时间</dt><dd>{formatDate(user.created_at)}</dd></div>
      </dl>
    </section>
    <section className="panel account-password">
      <div className="panel__heading"><div><span>修改密码</span><small>CHANGE PASSWORD</small></div></div>
      <div className="account-password__body">
        <div className="account-security-copy"><b>修改后需要重新登录</b><p>密码更新会立即使当前及其他设备上的旧访问令牌和刷新令牌失效。缓存中的旧会话记录将按有效期自动清理。</p></div>
        <form onSubmit={submit}>
          <label>当前密码<input name="current_password" type="password" autoComplete="current-password" maxLength={1024} required /></label>
          <label>新密码<input name="new_password" type="password" autoComplete="new-password" minLength={8} maxLength={128} required /><small>8–128 个字符，至少包含字母和数字。</small></label>
          <label>确认新密码<input name="confirmation" type="password" autoComplete="new-password" minLength={8} maxLength={128} required /></label>
          {error && <p className="form-error" role="alert">{error}</p>}
          <button className="button button--dark" disabled={pending}>{pending ? "正在更新…" : "更新密码"}<ArrowRight size={14} strokeWidth={2.2} aria-hidden /></button>
        </form>
      </div>
    </section>
  </div>;
}

function statusLabel(status: string) {
  if (status === "active") return "正常";
  if (status === "disabled") return "已停用";
  return "受限";
}
function formatDate(value: string) {
  if (!value) return "—";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return "—";
  return new Intl.DateTimeFormat("zh-CN", { year: "numeric", month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", hour12: false }).format(date);
}
