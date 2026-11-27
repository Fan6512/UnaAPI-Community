"use client";

import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";
import { FormEvent, useCallback, useEffect, useState } from "react";
import { ArrowRight } from "lucide-react";
import { deviceRequestHeaders } from "@/lib/device-id";
import { CaptchaChallenge } from "@/components/captcha-challenge";
import { referralCodeSchema } from "@/lib/schemas";

// V1 生产环境固定要求邮箱验证码，避免构建期公开变量与后端策略不一致。
const verificationRequired = process.env.NODE_ENV === "production" || process.env.NEXT_PUBLIC_EMAIL_VERIFICATION_REQUIRED === "true";
const passwordPolicyMessage = "密码需为 8–128 个字符，且至少包含字母和数字";
const passwordLetterPattern = new RegExp("\\p{L}", "u");
const passwordDigitPattern = new RegExp("\\p{N}", "u");

// 与 Business API 的密码策略保持一致，避免提交后才显示内部英文校验错误。
function matchesPasswordPolicy(value: FormDataEntryValue | null): value is string {
  return typeof value === "string"
    && value.length >= 8
    && value.length <= 128
    && passwordLetterPattern.test(value)
    && passwordDigitPattern.test(value);
}

export function RegisterForm() {
  const legalBase = process.env.NEXT_PUBLIC_SITE_URL ?? "";
  const router = useRouter();
  const searchParams = useSearchParams();
  const [referralCode, setReferralCode] = useState(() => (searchParams.get("ref") ?? "").trim().toLowerCase());
  const [email, setEmail] = useState("");
  const [error, setError] = useState("");
  const [message, setMessage] = useState("");
  const [pending, setPending] = useState(false);
  const [sendingCode, setSendingCode] = useState(false);
  const [countdown, setCountdown] = useState(0);
  const [captchaRequired, setCaptchaRequired] = useState(false);
  const [captchaToken, setCaptchaToken] = useState("");
  const [captchaAttempt, setCaptchaAttempt] = useState(0);
  const onCaptchaToken = useCallback((token: string) => setCaptchaToken(token), []);

  useEffect(() => {
    if (countdown <= 0) return;
    const timer = window.setTimeout(() => setCountdown((value) => Math.max(0, value - 1)), 1000);
    return () => window.clearTimeout(timer);
  }, [countdown]);

  async function sendCode() {
    setError("");
    setMessage("");
    if (!email || !email.includes("@")) {
      setError("请先输入有效的邮箱地址");
      return;
    }
    setSendingCode(true);
    try {
      const response = await fetch("/api/auth/registration-code", {
        method: "POST",
        headers: { "content-type": "application/json", ...deviceRequestHeaders() },
        body: JSON.stringify({ email, captcha_token: captchaToken }),
      });
      const payload = await response.json();
      if (!response.ok) {
        if (payload.code === "CAPTCHA_REQUIRED") {
          setCaptchaRequired(true);
          setCaptchaToken("");
          setCaptchaAttempt((value) => value + 1);
        }
        throw new Error(payload.message || "验证码发送失败，请稍后重试");
      }
      setMessage(payload.message || "验证码邮件已发送");
      setCountdown(60);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "验证码发送失败，请稍后重试");
    } finally {
      setSendingCode(false);
    }
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setError("");
    setMessage("");
    const form = new FormData(event.currentTarget);
    const password = form.get("password");
    if (!matchesPasswordPolicy(password)) {
      setError(passwordPolicyMessage);
      return;
    }
    if (password !== form.get("confirm_password")) {
      setError("两次输入的密码不一致");
      return;
    }
    setPending(true);
    try {
      const body: Record<string, FormDataEntryValue | null> = { email: form.get("email"), password };
      if (verificationRequired) body.verification_code = form.get("verification_code");
      body.captcha_token = captchaToken;
      if (referralCode.trim()) {
        const parsedReferralCode = referralCodeSchema.safeParse(referralCode);
        if (!parsedReferralCode.success) {
          setError(parsedReferralCode.error.issues[0]?.message ?? "邀请码格式不正确");
          return;
        }
        body.referral_code = parsedReferralCode.data;
      }
      const response = await fetch("/api/auth/register", {
        method: "POST",
        headers: { "content-type": "application/json", ...deviceRequestHeaders() },
        body: JSON.stringify(body),
      });
      const payload = await response.json();
      if (!response.ok) {
        if (payload.code === "CAPTCHA_REQUIRED") {
          setCaptchaRequired(true);
          setCaptchaToken("");
          setCaptchaAttempt((value) => value + 1);
        }
        throw new Error(payload.message || "注册失败，请稍后重试");
      }
      router.replace("/console");
      router.refresh();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "注册失败，请稍后重试");
    } finally {
      setPending(false);
    }
  }

  return (
    <form className="auth-form" onSubmit={submit}>
      <label>邮箱地址<input name="email" type="email" autoComplete="email" placeholder="name@company.com" value={email} onChange={(event) => setEmail(event.target.value)} required /></label>
      {verificationRequired && (
        <label>邮箱验证码
          <span className="verification-row">
            <input name="verification_code" type="text" autoComplete="one-time-code" inputMode="numeric" pattern="[0-9]{6}" maxLength={6} placeholder="6 位验证码" required />
            <button type="button" className="secondary-button" onClick={sendCode} disabled={sendingCode || countdown > 0}>
              {sendingCode ? "发送中…" : countdown > 0 ? countdown + " 秒后重试" : "发送验证码"}
            </button>
          </span>
        </label>
      )}
      <label>设置密码<input name="password" type="password" autoComplete="new-password" placeholder="至少 8 位，包含字母和数字" minLength={8} maxLength={128} required /></label>
      <label>确认密码<input name="confirm_password" type="password" autoComplete="new-password" placeholder="再次输入密码" minLength={8} maxLength={128} required /></label>
      <label>邀请码（选填）
        <input name="referral_code" type="text" autoComplete="off" value={referralCode} onChange={(event) => setReferralCode(event.target.value.toLowerCase())} maxLength={32} placeholder="可填写或修改邀请人的邀请码" aria-describedby="referral-code-note" />
        <small className="auth-field-note" id="referral-code-note">邀请关系只建立一次，注册后不可更改；链接中的邀请码可覆盖或清空。</small>
      </label>
      <label className="check-row"><input name="agreement" type="checkbox" required /><span>我已阅读并同意 <a href={legalBase + "/legal/user-agreement.html"} target="_blank" rel="noreferrer">用户协议</a>、<a href={legalBase + "/legal/privacy-policy.html"} target="_blank" rel="noreferrer">隐私政策</a>与<a href={legalBase + "/legal/recharge-agreement.html"} target="_blank" rel="noreferrer">充值协议</a></span></label>
      {captchaRequired && <CaptchaChallenge key={captchaAttempt} action="register" onToken={onCaptchaToken} />}
      {error && <p className="form-error" role="alert">{error}</p>}
      {message && <p className="form-success" role="status">{message}</p>}
      <button className="button button--dark" disabled={pending || (captchaRequired && !captchaToken)}>{pending ? "正在创建…" : "创建账号"}<ArrowRight size={14} strokeWidth={2.2} aria-hidden /></button>
      <p className="form-switch">已有账号？<Link href="/login">返回登录</Link></p>
    </form>
  );
}
