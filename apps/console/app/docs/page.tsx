import Link from "next/link";
import { ArrowRight } from "lucide-react";
import { CodeBlock, DocsShell } from "@/components/docs-shell";

const curlExample = `curl https://api.unaapi.com/v1/chat/completions \\
  -H "Authorization: Bearer una_your_api_key" \\
  -H "Content-Type: application/json" \\
  -d '{
    "model": "your-model-id",
    "messages": [{"role": "user", "content": "你好"}],
    "stream": false
  }'`;

export default function DocsPage() {
  return (
    <DocsShell active="overview" title="UnaAPI 接入概览" description="使用统一 Base URL、API Key 与公共模型别名调用 UnaAPI 的 OpenAI 兼容接口。">
      <section className="docs-section">
        <h2>三个接入要素</h2>
        <div className="docs-card-grid">
          <article><span>01</span><h3>Base URL</h3><code>https://api.unaapi.com/v1</code><p>所有公开 API 请求均从该地址开始。</p></article>
          <article><span>02</span><h3>API Key</h3><code>una_your_api_key</code><p>在控制台创建，并通过 Bearer Header 发送。</p></article>
          <article><span>03</span><h3>公共别名</h3><code>your-model-id</code><p>从模型广场选择当前已启用的公开别名。</p></article>
        </div>
      </section>
      <section className="docs-section"><h2>最小请求</h2><CodeBlock label="curl">{curlExample}</CodeBlock></section>
      <section className="docs-callout"><h2>继续接入</h2><p>查看服务端快速开始，或按移动端安全架构接入。</p><div className="docs-actions"><Link className="button button--dark" href="/docs/getting-started">打开快速开始 <ArrowRight aria-hidden="true" /></Link><Link className="button button--outline" href="/docs/mobile">移动端接入 <ArrowRight aria-hidden="true" /></Link></div></section>
    </DocsShell>
  );
}
