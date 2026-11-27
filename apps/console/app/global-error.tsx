"use client";

export default function GlobalError({ reset }: { error: Error & { digest?: string }; reset: () => void }) {
  return (
    <html lang="zh-CN">
      <body>
        <main className="error-page">
          <span className="eyebrow">TEMPORARY ERROR</span>
          <h1>控制台暂时无法加载</h1>
          <p>请稍后重试；如果问题持续存在，请联系 UnaAPI 支持。</p>
          <button className="button button--dark compact" onClick={reset}>重新加载</button>
        </main>
      </body>
    </html>
  );
}