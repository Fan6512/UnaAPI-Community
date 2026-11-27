"use client";

import { FormEvent, useEffect, useRef, useState } from "react";
import { Check, Clipboard, KeyRound, LoaderCircle, ShieldCheck } from "lucide-react";
import { QRCodeSVG } from "qrcode.react";
import { ErrorSummary } from "@/components/error-summary";
import type { AdminChallengeStage } from "@/lib/admin-types";
import { clientIdempotencyKey } from "@/lib/client-idempotency";
import { copyText } from "@/lib/copy-text";
import { adminPath } from "@/lib/paths";

type APIError = { code?: string; message?: string };

async function postJSON(path: string, body: unknown) {
  const response = await fetch(adminPath(path), {
    method: "POST",
    credentials: "same-origin",
    headers: { "content-type": "application/json", "x-idempotency-key": clientIdempotencyKey() },
    body: JSON.stringify(body),
  });
  const payload = await response.json().catch(() => ({ message: "管理服务返回了无效响应" }));
  if (!response.ok) throw new Error((payload as APIError).message || "请求失败");
  return payload as Record<string, unknown>;
}

function goToStage(stage: AdminChallengeStage) {
  const routes: Record<AdminChallengeStage, string> = {
    password_change: "/initial-password",
    mfa_enrollment: "/mfa/enroll",
    mfa_verification: "/mfa/verify",
  };
  window.location.assign(adminPath(routes[stage]));
}

export function LoginForm() {
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setPending(true);
    setError(null);
    const data = new FormData(event.currentTarget);
    try {
      const payload = await postJSON("/api/auth/login", { email: data.get("email"), password: data.get("password") });
      goToStage(payload.stage as AdminChallengeStage);
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : "登录失败");
      setPending(false);
    }
  }
  return (
    <form method="post" className="auth-form" onSubmit={submit} aria-busy={pending}>
      <ErrorSummary message={error} />
      <label>管理员邮箱<input name="email" type="email" autoComplete="username" required maxLength={254} /></label>
      <label>密码<input name="password" type="password" autoComplete="current-password" required maxLength={256} /></label>
      <button className="button button--primary" disabled={pending} type="submit">
        {pending ? <LoaderCircle className="spin" aria-hidden="true" /> : <KeyRound aria-hidden="true" />}
        {pending ? "验证中" : "继续安全验证"}
      </button>
      <p className="form-note">密码验证成功后仍需完成动态口令，系统不会直接建立管理会话。</p>
    </form>
  );
}

export function InitialPasswordForm() {
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const form = event.currentTarget;
    const data = new FormData(form);
    const password = String(data.get("password") || "");
    if (password !== data.get("confirm")) {
      setError("两次输入的密码不一致");
      return;
    }
    setPending(true);
    setError(null);
    try {
      const payload = await postJSON("/api/auth/initial-password", { password });
      form.reset();
      goToStage(payload.stage as AdminChallengeStage);
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : "密码更新失败");
      setPending(false);
    }
  }
  return (
    <form method="post" className="auth-form" onSubmit={submit} aria-busy={pending}>
      <ErrorSummary message={error} />
      <label>新密码<input name="password" type="password" autoComplete="new-password" minLength={12} maxLength={128} required /></label>
      <label>确认新密码<input name="confirm" type="password" autoComplete="new-password" minLength={12} maxLength={128} required /></label>
      <ul className="password-rules" aria-label="密码要求"><li>至少 12 位</li><li>包含字母和数字</li><li>不要复用用户端密码</li></ul>
      <button className="button button--primary" disabled={pending} type="submit">
        {pending ? <LoaderCircle className="spin" aria-hidden="true" /> : <ShieldCheck aria-hidden="true" />}
        {pending ? "更新中" : "更新并继续"}
      </button>
    </form>
  );
}

export function MFAEnrollmentForm() {
  const started = useRef(false);
  const [enrollment, setEnrollment] = useState<{ secret: string; uri: string } | null>(null);
  const [recoveryCodes, setRecoveryCodes] = useState<string[] | null>(null);
  const [pending, setPending] = useState(false);
  const [secretCopied, setSecretCopied] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (started.current) return;
    started.current = true;
    postJSON("/api/auth/mfa/enroll", {})
      .then((payload) => {
        if (typeof payload.secret !== "string" || typeof payload.uri !== "string") throw new Error("MFA 服务响应无效");
        setEnrollment({ secret: payload.secret, uri: payload.uri });
      })
      .catch((reason) => setError(reason instanceof Error ? reason.message : "无法开始 MFA 绑定"));
  }, []);

  async function copyEnrollmentSecret() {
    if (!enrollment) return;
    try {
      await copyText(enrollment.secret);
      setSecretCopied(true);
      setError(null);
    } catch {
      setError("复制失败，请长按或选择手动密钥进行复制");
    }
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setPending(true);
    setError(null);
    const data = new FormData(event.currentTarget);
    try {
      const payload = await postJSON("/api/auth/mfa/confirm", { code: data.get("code") });
      if (!Array.isArray(payload.recovery_codes) || !payload.recovery_codes.every((value) => typeof value === "string")) throw new Error("恢复码响应无效");
      setRecoveryCodes(payload.recovery_codes as string[]);
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : "动态口令验证失败");
    } finally {
      setPending(false);
    }
  }

  if (recoveryCodes) return <RecoveryCodes codes={recoveryCodes} />;
  return (
    <div className="enrollment-flow">
      <ErrorSummary message={error} />
      {!enrollment ? (
        <div className="loading-panel"><LoaderCircle className="spin" aria-hidden="true" /><span>正在生成一次性绑定信息</span></div>
      ) : (
        <>
          <div className="qr-panel">
            <div className="qr-panel__code"><QRCodeSVG value={enrollment.uri} size={240} level="M" marginSize={4} title="UnaAPI 管理员 TOTP 绑定二维码" /></div>
            <div><h3>扫描二维码</h3><p>使用支持 TOTP 的密码管理器或身份验证器扫描。二维码只用于本次绑定。</p><details><summary>无法扫码？查看手动密钥</summary><div className="qr-panel__manual"><code>{enrollment.secret}</code><button className="qr-panel__copy" type="button" onClick={copyEnrollmentSecret}><Clipboard aria-hidden="true" /><span aria-live="polite">{secretCopied ? "已复制" : "复制密钥"}</span></button></div></details></div>
          </div>
          <form method="post" className="auth-form auth-form--compact" onSubmit={submit} aria-busy={pending}>
            <label>6 位动态口令<input name="code" inputMode="numeric" autoComplete="one-time-code" pattern="[0-9]{6}" maxLength={6} required /></label>
            <button className="button button--primary" disabled={pending} type="submit">{pending ? <LoaderCircle className="spin" /> : <Check />}确认绑定</button>
          </form>
        </>
      )}
    </div>
  );
}

function RecoveryCodes({ codes }: { codes: string[] }) {
  const [copied, setCopied] = useState(false);
  const [error, setError] = useState<string | null>(null);
  async function copy() {
    try {
      await copyText(codes.join("\n"));
      setCopied(true);
      setError(null);
    } catch {
      setError("复制失败，请逐项选择恢复码并手动复制");
    }
  }
  return (
    <section className="recovery-panel" aria-labelledby="recovery-title">
      <ErrorSummary message={error} />
      <div className="recovery-panel__notice"><ShieldCheck aria-hidden="true" /><div><h3 id="recovery-title">保存恢复码</h3><p>每个恢复码只能使用一次。关闭此页面后系统不会再次显示这些明文。</p></div></div>
      <ol>{codes.map((code, index) => <li key={code}><span>{String(index + 1).padStart(2, "0")}</span><code>{code}</code></li>)}</ol>
      <div className="button-row">
        <button className="button button--secondary" type="button" onClick={copy}><Clipboard aria-hidden="true" /><span aria-live="polite">{copied ? "已复制" : "复制全部"}</span></button>
        <button className="button button--primary" type="button" onClick={() => window.location.assign(adminPath("/dashboard"))}>我已安全保存</button>
      </div>
    </section>
  );
}

export function MFAVerificationForm() {
  const [recovery, setRecovery] = useState(false);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setPending(true);
    setError(null);
    const data = new FormData(event.currentTarget);
    try {
      await postJSON("/api/auth/mfa/verify", { code: data.get("code"), recovery });
      window.location.assign(adminPath("/dashboard"));
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : "安全验证失败");
      setPending(false);
    }
  }
  return (
    <form method="post" className="auth-form" onSubmit={submit} aria-busy={pending}>
      <ErrorSummary message={error} />
      <div className="segmented" role="group" aria-label="验证方式">
        <button type="button" aria-pressed={!recovery} onClick={() => setRecovery(false)}>动态口令</button>
        <button type="button" aria-pressed={recovery} onClick={() => setRecovery(true)}>恢复码</button>
      </div>
      <label>{recovery ? "一次性恢复码" : "6 位动态口令"}<input name="code" inputMode={recovery ? "text" : "numeric"} autoComplete="one-time-code" minLength={6} maxLength={64} required /></label>
      <button className="button button--primary" disabled={pending} type="submit">{pending ? <LoaderCircle className="spin" /> : <ShieldCheck />}验证并进入</button>
      {recovery && <p className="form-note">恢复码使用后立即作废。登录后请在设置中重新生成并妥善保存。</p>}
    </form>
  );
}
