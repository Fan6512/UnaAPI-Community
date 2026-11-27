import Link from "next/link";
import Image from "next/image";
import { ArrowRight, Check } from "lucide-react";
import type { CatalogModel, ModelCapability, ModelType } from "@/lib/model-types";
import { readCatalogListPayload } from "@/lib/model-types";

export const dynamic = "force-static";

const typeLabels: Record<ModelType, string> = {
  text: "文本生成",
  image: "图像生成",
  video: "视频生成",
  embedding: "向量嵌入",
  audio: "语音合成",
  rerank: "重排序",
  moderation: "内容审核",
};

const capabilityLabels: Record<ModelCapability, string> = {
  vision: "视觉理解",
  function_calling: "函数调用",
  json_mode: "JSON 输出",
  thinking: "深度推理",
  streaming: "流式输出",
};

const capabilityIcons: Record<ModelCapability, string> = {
  vision: "👁️",
  function_calling: "⚡",
  json_mode: "{ }",
  thinking: "🧠",
  streaming: "〰️",
};

async function getPublicModels(): Promise<CatalogModel[]> {
  const apiUrl = process.env.BUSINESS_API_URL || "http://localhost:8787";

  const res = await fetch(`${apiUrl}/api/v1/models`, {
    cache: "force-cache",
    signal: AbortSignal.timeout(5_000),
    headers: { "Accept": "application/json" },
  });

  if (!res.ok) throw new Error("Catalog unavailable");

  const payload = await res.json();
  const models = readCatalogListPayload(payload);

  if (!models) throw new Error("Invalid catalog response");
  return models;
}

export default async function PublicModelsPage() {
  let models: CatalogModel[] = [];
  let error = "";

  try {
    models = await getPublicModels();
  } catch {
    error = "模型目录暂时不可用";
  }

  return (
    <>
      <header className="public-nav">
        <div className="shell public-nav__inner">
          <Link className="public-brand" href="/" aria-label="UnaAPI 首页">
            <span className="brand-logo" aria-hidden="true">
              <Image className="brand-logo__dark" src="/unaapi-logo-brand-white.png" alt="" width={181} height={40} priority />
              <Image className="brand-logo__light" src="/unaapi-logo-brand.png" alt="" width={181} height={40} priority />
            </span>
          </Link>
          <nav className="public-nav__links" aria-label="主导航">
            <Link href="/#capabilities">产品能力</Link>
            <Link href="/models" className="active">模型广场</Link>
            <Link href="/docs">开发文档</Link>
          </nav>
          <div className="public-nav__actions">
            <Link className="nav-login" href="/login">登录</Link>
            <Link className="button button--primary button--compact" href="/register">
              立即接入 <ArrowRight aria-hidden="true" />
            </Link>
          </div>
        </div>
      </header>

      <main className="public-main">
        <section className="shell public-hero public-hero--compact">
          <p className="eyebrow">MODEL CATALOG</p>
          <h1>模型广场</h1>
          <p className="hero-desc">
            统一接入国内主流 AI 模型，兼容 OpenAI SDK。这里展示模型目录快照，不代表实时可用性；最新目录与服务状态请登录控制台查看。
          </p>
        </section>

        {error ? (
          <section className="shell catalog-empty">
            <div className="empty-state">
              <h2>模型目录暂时不可用</h2>
              <p>本次目录快照未能获取，请登录控制台查看最新模型目录。</p>
              <Link className="button button--primary" href="/console/models">前往控制台模型广场</Link>
            </div>
          </section>
        ) : models.length === 0 ? (
          <section className="shell catalog-empty">
            <div className="empty-state">
              <h2>本次目录快照暂无模型</h2>
              <p>最新模型目录与服务状态请登录控制台查看。</p>
            </div>
          </section>
        ) : (
          <section className="shell public-models-section">
            <div className="models-stats">
              <div className="stat-card">
                <span className="stat-value">{models.length}</span>
                <span className="stat-label">快照收录模型</span>
              </div>
              <div className="stat-card">
                <span className="stat-value">{models.filter(m => m.playground_supported).length}</span>
                <span className="stat-label">支持在线测试</span>
              </div>
              <div className="stat-card">
                <span className="stat-value">{models.filter(m => m.api_format === "openai").length}</span>
                <span className="stat-label">OpenAI 兼容</span>
              </div>
            </div>

            <div className="public-models-grid">
              {models.map((model) => (
                <article className="public-model-card" key={model.model}>
                  <div className="model-card__head">
                    <div className="model-type-badge">{typeLabels[model.type]}</div>
                    {model.playground_supported && (
                      <div className="model-playground-badge">
                        <Check size={12} strokeWidth={2.5} aria-hidden="true" />
                        <span>Playground</span>
                      </div>
                    )}
                  </div>

                  <div className="model-card__body">
                    <h2 className="model-display-name">{model.display_name}</h2>
                    <code className="model-alias">{model.model}</code>

                    <dl className="model-specs">
                      <div>
                        <dt>上下文窗口</dt>
                        <dd>{formatContext(model.max_context)}</dd>
                      </div>
                      <div>
                        <dt>接口协议</dt>
                        <dd>{model.api_format === "openai" ? "OpenAI 兼容" : model.api_format.toUpperCase()}</dd>
                      </div>
                    </dl>

                    {model.capabilities.length > 0 && (
                      <div className="model-capabilities" aria-label="模型能力">
                        {model.capabilities.map((cap) => (
                          <span className="capability-tag" key={cap} title={capabilityLabels[cap]}>
                            <span className="capability-icon" aria-hidden="true">{capabilityIcons[cap]}</span>
                            <span>{capabilityLabels[cap]}</span>
                          </span>
                        ))}
                      </div>
                    )}
                  </div>

                  <div className="model-card__footer">
                    <Link className="model-detail-link" href="/console/models">
                      在控制台查看 <ArrowRight size={14} strokeWidth={2} aria-hidden="true" />
                    </Link>
                  </div>
                </article>
              ))}
            </div>

            <div className="models-cta">
              <p>准备好接入了吗？</p>
              <div className="models-cta__actions">
                <Link className="button button--primary" href="/register">
                  立即注册 <ArrowRight aria-hidden="true" />
                </Link>
                <Link className="button button--secondary" href="/docs">
                  查看接入文档
                </Link>
              </div>
            </div>
          </section>
        )}
      </main>

      <footer className="site-footer">
        <div className="shell">
          <div className="footer-top">
            <div className="footer-brand">
              <span className="brand-logo" aria-hidden="true">
                <Image className="brand-logo__dark" src="/unaapi-logo-brand-white.png" alt="" width={181} height={40} />
                <Image className="brand-logo__light" src="/unaapi-logo-brand.png" alt="" width={181} height={40} />
              </span>
              <p>国内 AI 模型统一接入平台。</p>
            </div>
            <div className="footer-column">
              <strong>产品</strong>
              <Link href="/models">模型广场</Link>
              <Link href="/console">控制台</Link>
              <Link href="/register">立即接入</Link>
            </div>
            <div className="footer-column">
              <strong>开发者</strong>
              <Link href="/docs">开发文档</Link>
              <Link href="/docs/getting-started">快速开始</Link>
              <Link href="/console/playground">Playground</Link>
            </div>
            <div className="footer-column">
              <strong>服务与政策</strong>
              <a href="/legal/user-agreement.html">用户协议</a>
              <a href="/legal/privacy-policy.html">隐私政策</a>
              <a href="/legal/recharge-agreement.html">用户充值协议</a>
            </div>
          </div>
          <div className="company-info">
            <div>
              <strong>河南熙宛通讯科技有限公司</strong>
              <span>Una 品牌运营主体</span>
              <span>服务邮箱：<a href="mailto:service@unaapi.com">service@unaapi.com</a></span>
              <span>商务合作：<a href="mailto:business@unaapi.com">business@unaapi.com</a></span>
            </div>
            <div>
              <span>ICP备案：办理准备中，取得后公示</span>
              <span>公安备案：待网站备案完成后依法办理</span>
              <span>© 2026 Una. All rights reserved. · 简体中文</span>
            </div>
          </div>
        </div>
      </footer>
    </>
  );
}

function formatContext(value: number): string {
  if (value <= 0) return "未标注";
  if (value >= 1_000_000) return `${(value / 1_000_000).toFixed(1)}M tokens`;
  if (value >= 1_000) return `${(value / 1_000).toFixed(0)}K tokens`;
  return `${value.toLocaleString("zh-CN")} tokens`;
}
