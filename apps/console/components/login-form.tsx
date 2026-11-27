"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import { FormEvent, useCallback, useState } from "react";
import { ArrowRight } from "lucide-react";
import { deviceRequestHeaders } from "@/lib/device-id";
import { CaptchaChallenge } from "@/components/captcha-challenge";

export function LoginForm({ notice = "" }: { notice?: string }) {
  const router = useRouter();
  const [error, setError] = useState("");
  const [pending, setPending] = useState(false);
  const [captchaRequired, setCaptchaRequired] = useState(false);
  const [captchaToken, setCaptchaToken] = useState("");
  const [captchaAttempt, setCaptchaAttempt] = useState(0);
  const [wechatNotice, setWechatNotice] = useState("");
  const wechatLoginEnabled = process.env.NEXT_PUBLIC_WECHAT_LOGIN_ENABLED === "true";
  const onCaptchaToken = useCallback((token: string) => setCaptchaToken(token), []);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setError("");
    setPending(true);
    const form = new FormData(event.currentTarget);
    try {
      const response = await fetch("/api/auth/login", {
        method: "POST",
        headers: { "content-type": "application/json", ...deviceRequestHeaders() },
        body: JSON.stringify({ email: form.get("email"), password: form.get("password"), captcha_token: captchaToken }),
      });
      const payload = await response.json();
      if (!response.ok) {
        if (payload.code === "CAPTCHA_REQUIRED") {
          setCaptchaRequired(true);
          setCaptchaToken("");
          setCaptchaAttempt((value) => value + 1);
        }
        throw new Error(payload.message || "登录失败，请稍后重试");
      }
      router.replace("/console");
      router.refresh();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "登录失败，请稍后重试");
    } finally {
      setPending(false);
    }
  }

  return (
    <form className="auth-form" onSubmit={submit}>
      <label>邮箱地址<input name="email" type="email" autoComplete="email" placeholder="name@company.com" required /></label>
      <label><span className="label-row"><span>密码</span><Link href="/forgot-password">忘记密码？</Link></span><input name="password" type="password" autoComplete="current-password" placeholder="输入登录密码" minLength={8} required /></label>
      {captchaRequired && <CaptchaChallenge key={captchaAttempt} action="login" onToken={onCaptchaToken} />}
      {notice && <p className="form-success" role="status">{notice}</p>}
      {error && <p className="form-error" role="alert">{error}</p>}
      <button className="button button--dark" disabled={pending || (captchaRequired && !captchaToken)}>{pending ? "正在登录…" : "登录控制台"}<ArrowRight size={14} strokeWidth={2.2} aria-hidden /></button>
      {wechatLoginEnabled ? <a className="button button--outline" href="/api/auth/wechat/start">微信扫码登录</a> : <button className="button button--outline" type="button" onClick={() => setWechatNotice("微信登录正在准备中，暂未上线。")}>微信扫码登录</button>}
      {wechatNotice && <p className="auth-toast" role="status">{wechatNotice}</p>}
      <p className="form-switch">还没有账号？<Link href="/register">创建账号</Link></p>
    </form>
  );
}
