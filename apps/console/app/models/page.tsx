import Link from "next/link";
import { ArrowRight } from "lucide-react";
import { getCatalogModels } from "@/lib/model-catalog";
import type { CatalogModel, ModelCapability, ModelType } from "@/lib/model-types";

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

export default async function ModelsPage() {
  let models: CatalogModel[] = [];
  let unavailable = false;
  try {
    models = await getCatalogModels();
  } catch {
    unavailable = true;
  }

  return (
    <main className="public-shell">
      <header className="public-header">
        <Link className="public-brand" href="/models">UnaAPI</Link>
        <nav aria-label="公共导航"><Link href="/docs">接入文档</Link><Link className="button button--dark compact" href="/login">登录控制台</Link></nav>
      </header>
      <section className="public-hero">
        <span className="eyebrow">MODEL CATALOG</span>
        <h1>模型广场</h1>
        <p>这里只展示当前已启用的 UnaAPI 公共模型别名与可公开能力。</p>
      </section>

      {unavailable ? (
        <section className="catalog-state" role="status"><h2>模型目录暂时不可用</h2><p>请稍后刷新页面重试。</p></section>
      ) : models.length === 0 ? (
        <section className="catalog-state"><h2>暂时没有可用模型</h2><p>目录为空是正常状态；模型完成准入后会自动出现在这里。</p></section>
      ) : (
        <section className="model-grid" aria-label="已启用模型">
          {models.map((model) => (
            <article className="model-card" key={model.model}>
              <div className="model-card__top"><span>{typeLabels[model.type]}</span>{model.playground_supported && <small>支持在线测试</small>}</div>
              <h2>{model.display_name}</h2>
              <code>{model.model}</code>
              <dl><div><dt>上下文</dt><dd>{formatContext(model.max_context)}</dd></div><div><dt>接口格式</dt><dd>{model.api_format.toUpperCase()}</dd></div></dl>
              <div className="tag-list">{model.capabilities.length > 0 ? model.capabilities.map((item) => <span key={item}>{capabilityLabels[item]}</span>) : <span>基础能力</span>}</div>
              <Link className="text-link" href={`/models/${encodeURIComponent(model.model)}`}>查看详情 <ArrowRight aria-hidden="true" /></Link>
            </article>
          ))}
        </section>
      )}
    </main>
  );
}

function formatContext(value: number): string {
  if (value <= 0) return "未标注";
  if (value >= 1024 && value % 1024 === 0) return `${value / 1024}K tokens`;
  return `${value.toLocaleString("zh-CN")} tokens`;
}
