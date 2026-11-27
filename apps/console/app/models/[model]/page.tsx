import Link from "next/link";
import { notFound } from "next/navigation";
import { getCatalogModel, ModelCatalogError } from "@/lib/model-catalog";
import type { ModelCapability, ModelType } from "@/lib/model-types";

export const dynamic = "force-dynamic";

const typeLabels: Record<ModelType, string> = {
  text: "文本",
  image: "图像",
  video: "视频",
  embedding: "向量",
  audio: "音频",
  rerank: "重排",
  moderation: "内容安全",
};

const capabilityLabels: Record<ModelCapability, string> = {
  vision: "视觉理解",
  function_calling: "工具调用",
  json_mode: "JSON 模式",
  thinking: "深度思考",
  streaming: "流式输出",
};

export default async function ModelDetailPage({ params }: { params: Promise<{ model: string }> }) {
  const { model: alias } = await params;
  let model;
  try {
    model = await getCatalogModel(alias);
  } catch (error) {
    if (error instanceof ModelCatalogError && error.kind === "not_found") notFound();
    return (
      <main className="public-shell">
        <header className="public-header"><Link className="public-brand" href="/models">UnaAPI</Link><Link href="/models">返回模型广场</Link></header>
        <section className="catalog-state"><h1>模型目录暂时不可用</h1><p>请稍后刷新页面重试。</p></section>
      </main>
    );
  }

  return (
    <main className="public-shell">
      <header className="public-header">
        <Link className="public-brand" href="/models">UnaAPI</Link>
        <nav aria-label="公共导航"><Link href="/models">模型广场</Link><Link href="/docs">接入文档</Link></nav>
      </header>
      <article className="model-detail">
        <Link className="back-link" href="/models">← 返回模型广场</Link>
        <span className="eyebrow">{typeLabels[model.type]} MODEL</span>
        <h1>{model.display_name}</h1>
        <code className="model-alias">{model.model}</code>
        <p>通过 UnaAPI 公共别名接入；目录只呈现当前已启用模型的公开能力。</p>
        <dl className="detail-grid">
          <div><dt>公共别名</dt><dd>{model.model}</dd></div>
          <div><dt>模型类型</dt><dd>{typeLabels[model.type]}</dd></div>
          <div><dt>最大上下文</dt><dd>{formatContext(model.max_context)}</dd></div>
          <div><dt>API 格式</dt><dd>{model.api_format.toUpperCase()}</dd></div>
        </dl>
        <section className="detail-section"><h2>公开能力</h2><div className="tag-list">{model.capabilities.length > 0 ? model.capabilities.map((item) => <span key={item}>{capabilityLabels[item]}</span>) : <span>基础能力</span>}</div></section>
        <div className="detail-actions"><Link className="button button--dark" href="/docs/getting-started">立即接入</Link>{model.playground_supported && <Link className="button button--outline" href={`/console/playground?model=${encodeURIComponent(model.model)}`}>登录后在线测试</Link>}</div>
      </article>
    </main>
  );
}

function formatContext(value: number): string {
  if (value <= 0) return "未标注";
  if (value >= 1024 && value % 1024 === 0) return `${value / 1024}K tokens`;
  return `${value.toLocaleString("zh-CN")} tokens`;
}