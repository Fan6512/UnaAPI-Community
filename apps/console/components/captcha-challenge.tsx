"use client";

import { useEffect, useRef } from "react";

type TurnstileAPI = {
  render: (element: HTMLElement, options: Record<string, unknown>) => string;
  remove: (widgetID: string) => void;
};

declare global { interface Window { turnstile?: TurnstileAPI } }

const scriptURL = "https://challenges.cloudflare.com/turnstile/v0/api.js?render=explicit";

export function CaptchaChallenge({ action, onToken }: { action: "login" | "register"; onToken: (token: string) => void }) {
  const siteKey = process.env.NEXT_PUBLIC_CAPTCHA_SITE_KEY ?? "";
  const elementRef = useRef<HTMLDivElement>(null);
  const widgetRef = useRef<string>("");

  useEffect(() => {
    if (!siteKey || !elementRef.current) return;
    let cancelled = false;
    let attempts = 0;
    let timer = 0;
    let script = document.querySelector<HTMLScriptElement>(`script[src="${scriptURL}"]`);
    if (!script) {
      script = document.createElement("script");
      script.src = scriptURL;
      script.async = true;
      script.defer = true;
      document.head.appendChild(script);
    }
    const render = () => {
      if (cancelled || !elementRef.current) return;
      if (!window.turnstile) {
        if (attempts++ < 100) timer = window.setTimeout(render, 50);
        return;
      }
      widgetRef.current = window.turnstile.render(elementRef.current, {
        sitekey: siteKey,
        action,
        callback: (token: string) => onToken(token),
        "expired-callback": () => onToken(""),
        "error-callback": () => onToken(""),
      });
    };
    render();
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
      if (widgetRef.current && window.turnstile) window.turnstile.remove(widgetRef.current);
      widgetRef.current = "";
    };
  }, [action, onToken, siteKey]);

  if (!siteKey) return <p className="form-error" role="alert">安全验证暂不可用，请稍后再试</p>;
  return <div className="captcha-box" ref={elementRef} aria-label="安全验证" />;
}
