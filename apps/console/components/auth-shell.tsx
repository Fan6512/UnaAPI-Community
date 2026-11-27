import { Brand } from "./brand";

const quickstartExample = `const response = await fetch("/v1/chat/completions", {
  method: "POST",
  body: JSON.stringify({
    model: "your-model-id",
    stream: false,
  }),
});`;

export function AuthShell({
  eyebrow,
  title,
  description,
  children,
}: {
  eyebrow: string;
  title: string;
  description: string;
  children: React.ReactNode;
}) {
  return (
    <main className="auth-shell">
      <section className="auth-story">
        <Brand />
        <div className="auth-story__copy">
          <span className="eyebrow">{eyebrow}</span>
          <h1>一个 Key，连接可用的 AI 能力。</h1>
          <p>统一接口、统一鉴权与清晰账单，让你的产品专注于真正重要的体验。</p>
        </div>
        <div className="code-card" aria-label="API 调用示例">
          <div className="code-card__bar"><i /><i /><i /><span>quickstart.ts</span></div>
          <pre><code>{quickstartExample}</code></pre>
        </div>
        <p className="auth-story__note">公共模型别名 · OpenAI 兼容接口 · 人民币统一结算</p>
      </section>
      <section className="auth-panel">
        <div className="auth-panel__inner">
          <div className="auth-panel__heading">
            <span className="eyebrow">{eyebrow}</span>
            <h2>{title}</h2>
            <p>{description}</p>
          </div>
          {children}
        </div>
        <footer>© 2026 河南熙宛通讯科技有限公司</footer>
      </section>
    </main>
  );
}
