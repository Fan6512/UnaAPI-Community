"use client";

import { useEffect } from "react";
import { AlertCircle, RotateCcw } from "lucide-react";

export default function GlobalError({
  error,
  reset,
}: {
  error: Error & { digest?: string };
  reset: () => void;
}) {
  useEffect(() => {
    // 只记录到控制台，不上报到外部服务
    console.error("[admin] unhandled render error", error.digest ?? error.message);
  }, [error]);

  return (
    <html lang="zh-CN">
      <body>
        <main className="status-page">
          <section className="status-card" aria-labelledby="global-error-title">
            <span className="status-card__icon">
              <AlertCircle aria-hidden="true" />
            </span>
            <p className="kicker">UNHANDLED ERROR</p>
            <h1 id="global-error-title">渲染异常</h1>
            <p>
              管理界面遇到了未预期的错误。认证状态和后端数据不受影响，可以直接重试。
            </p>
            {error.digest && (
              <p style={{ fontFamily: "var(--mono)", fontSize: "11px", opacity: 0.6 }}>
                digest: {error.digest}
              </p>
            )}
            <button className="button button--primary" onClick={reset}>
              <RotateCcw aria-hidden="true" />
              重试
            </button>
          </section>
        </main>
      </body>
    </html>
  );
}
