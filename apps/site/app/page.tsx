import Image from "next/image";
import Link from "next/link";
import {
  ArrowRight,
  AudioLines,
  Check,
  ImageIcon,
  MessageSquareText,
  Route,
  Video,
} from "lucide-react";
import BlurText from "@/components/BlurText";
import { Reveal } from "./components/reveal";
import { ThemeToggle } from "./components/theme-toggle";

const providers: { name: string; icon: string; width?: number; height?: number }[] = [
  { name: "DeepSeek", icon: "/brands/deepseek-color.svg" },
  { name: "通义千问", icon: "/brands/qwen-color.svg" },
  { name: "智谱 GLM", icon: "/brands/zhipu-color.svg" },
  { name: "豆包", icon: "/brands/doubao-color.svg" },
  { name: "Kimi", icon: "/brands/kimi-color.svg" },
  { name: "MiniMax", icon: "/brands/minimax-color.svg" },
  { name: "腾讯混元", icon: "/brands/hunyuan-color.svg" },
  // 百度文心是 3:1 横向 wordmark，按真实比例给尺寸，避免被 32×32 盒子压成一小条
  { name: "百度文心", icon: "/brands/baidu-brand-color.svg", width: 72, height: 24 },
  { name: "讯飞星火", icon: "/brands/spark-color.svg" },
];

// 官网展示模型家族与能力方向，实时可用型号仍以控制台模型广场为准。
const models = [
  { name: "DeepSeek 推理模型", icon: "/brands/deepseek-color.svg", tags: ["文本", "推理", "流式"] },
  { name: "Qwen 通义模型", icon: "/brands/qwen-color.svg", tags: ["文本", "视觉", "长文本"] },
  { name: "GLM 智谱模型", icon: "/brands/zhipu-color.svg", tags: ["文本", "视觉", "工具调用"] },
  { name: "豆包多模态模型", icon: "/brands/doubao-color.svg", tags: ["文本", "视觉", "语音"] },
  { name: "Kimi 长文本模型", icon: "/brands/kimi-color.svg", tags: ["长文本", "推理", "流式"] },
  { name: "MiniMax 多模态模型", icon: "/brands/minimax-color.svg", tags: ["文本", "语音", "视频"] },
];

const routeEndpoints = [
  { label: "文本", icon: MessageSquareText, className: "route-endpoint--text" },
  { label: "图像", icon: ImageIcon, className: "route-endpoint--image" },
  { label: "视频", icon: Video, className: "route-endpoint--video" },
  { label: "语音", icon: AudioLines, className: "route-endpoint--audio" },
];

function BrandLogo({ priority = false }: { priority?: boolean }) {
  return (
    <span className="brand-logo" aria-hidden="true">
      <Image className="brand-logo__dark" src="/unaapi-logo-brand-white.png" alt="" width={181} height={40} priority={priority} />
      <Image className="brand-logo__light" src="/unaapi-logo-brand.png" alt="" width={181} height={40} priority={priority} />
    </span>
  );
}

function RoutingSignal() {
  return (
    <div className="routing-signal" aria-label="UnaAPI 将请求路由到文本、图像、视频和语音模型能力">
      <div className="routing-signal__meta">
        <span>UNA SIGNAL</span>
        <span className="routing-signal__live"><i aria-hidden="true" />LIVE</span>
      </div>
      <svg className="routing-signal__lines" viewBox="0 0 620 430" preserveAspectRatio="none" aria-hidden="true">
        <defs>
          <linearGradient id="rs-grad" x1="102" y1="215" x2="494" y2="215" gradientUnits="userSpaceOnUse">
            <stop offset="0" style={{ stopColor: "var(--signal)" }} stopOpacity="0.85" />
            <stop offset="1" style={{ stopColor: "var(--line-strong)" }} stopOpacity="0.55" />
          </linearGradient>
        </defs>
        <path className="rs-base" id="rs-path-1" d="M102 215 C230 215 262 64 494 64" />
        <path className="rs-base" id="rs-path-2" d="M102 215 C232 215 276 164 494 164" />
        <path className="rs-base" id="rs-path-3" d="M102 215 C232 215 276 266 494 266" />
        <path className="rs-base" id="rs-path-4" d="M102 215 C230 215 262 366 494 366" />
        <path className="routing-signal__stream routing-signal__stream--one" d="M102 215 C230 215 262 64 494 64" />
        <path className="routing-signal__stream routing-signal__stream--two" d="M102 215 C232 215 276 266 494 266" />
        <circle className="signal-pulse signal-pulse--one" cx="102" cy="215" r="5" />
        <circle className="signal-pulse signal-pulse--two" cx="322" cy="164" r="4" />
        <circle className="signal-pulse signal-pulse--three" cx="494" cy="266" r="4" />
        <circle className="signal-node" cx="494" cy="64" r="3" />
        <circle className="signal-node" cx="494" cy="164" r="3" />
        <circle className="signal-node" cx="494" cy="266" r="3" />
        <circle className="signal-node" cx="494" cy="366" r="3" />
        <circle className="signal-dot" r="3.5">
          <animateMotion dur="4.2s" repeatCount="indefinite" begin="-0.6s"><mpath href="#rs-path-1" /></animateMotion>
        </circle>
        <circle className="signal-dot" r="3">
          <animateMotion dur="5.1s" repeatCount="indefinite" begin="-2.3s"><mpath href="#rs-path-2" /></animateMotion>
        </circle>
        <circle className="signal-dot" r="3">
          <animateMotion dur="4.7s" repeatCount="indefinite" begin="-3.5s"><mpath href="#rs-path-4" /></animateMotion>
        </circle>
      </svg>
      <div className="route-origin">
        <span className="route-origin__ring" aria-hidden="true" />
        <Route aria-hidden="true" />
      </div>
      <span className="route-origin__label" aria-hidden="true">UNA KEY</span>
      {routeEndpoints.map(({ label, icon: Icon, className }) => (
        <div className={`route-endpoint ${className}`} key={label}>
          <Icon aria-hidden="true" />
          <span>{label}</span>
        </div>
      ))}
      <div className="routing-signal__caption"><i /><span>鉴权</span><i /><span>模型映射</span><i /><span>请求追踪</span></div>
    </div>
  );
}

function ProviderRail() {
  return (
    <section className="provider-rail" aria-label="国内模型生态">
      <div className="shell provider-rail__inner">
        <p className="section-kicker">国内模型生态</p>
        <div className="provider-mask">
          <div className="provider-track">
            {[...providers, ...providers].map((provider, index) => (
              <div className="provider" key={`${provider.name}-${index}`} aria-hidden={index >= providers.length}>
                <Image src={provider.icon} alt={index >= providers.length ? "" : provider.name} width={provider.width ?? 32} height={provider.height ?? 32} />
                <span>{provider.name}</span>
              </div>
            ))}
          </div>
        </div>
      </div>
    </section>
  );
}

function ModelCard({ model }: { model: (typeof models)[number] }) {
  return (
    <Link className="model-card" href="/models/">
      <div className="model-card__top">
        <div className="model-name">
          <Image src={model.icon} alt="" width={38} height={38} />
          <span>{model.name}</span>
        </div>
        <ArrowRight className="model-arrow" aria-hidden="true" />
      </div>
      <div className="tag-list">{model.tags.map((tag) => <span className="tag" key={tag}>{tag}</span>)}</div>
    </Link>
  );
}

export default function HomePage() {
  return (
    <>
      <a className="skip-link" href="#main-content">跳到主要内容</a>
      <main className="site-shell" id="main-content">
        <header className="shell site-nav">
          <Link className="site-logo" href="/" aria-label="UnaAPI 首页"><BrandLogo priority /></Link>
          <nav className="site-nav__links" aria-label="主导航">
            <a href="#capabilities">产品能力</a>
            <a href="/models/">模型广场</a>
            <a href="/docs/">开发文档</a>
          </nav>
          <div className="site-nav__actions">
            <ThemeToggle />
            <a className="nav-login" href="/login/">登录</a>
            <a className="button button--primary button--compact" href="/register/">立即接入 <ArrowRight aria-hidden="true" /></a>
          </div>
        </header>

        <section className="shell hero">
          <div className="hero__copy">
            <p className="eyebrow">国内 AI 模型统一接入平台</p>
            <BlurText
              className="hero-title"
              text="让国内 AI，成为稳定的产品能力"
              animateBy="letters"
              direction="bottom"
              delay={32}
              stepDuration={0.26}
            />
            <p className="hero-subtitle">一个密钥接入国内主流模型。统一鉴权、稳定别名、请求级用量可追溯——把接口差异挡在平台之外。</p>
            <div className="hero__actions">
              <a className="button button--primary" href="/register/">立即接入 <ArrowRight aria-hidden="true" /></a>
              <a className="button button--secondary" href="/docs/">查看开发文档</a>
            </div>
            <div className="proof-list" aria-label="产品特性">
              <span><Check aria-hidden="true" />统一鉴权</span>
              <span><Check aria-hidden="true" />稳定别名</span>
              <span><Check aria-hidden="true" />调用可追溯</span>
            </div>
          </div>
          <div className="hero__visual"><RoutingSignal /></div>
        </section>

        <ProviderRail />

        <section className="shell section" id="capabilities">
          <Reveal>
            <div className="section-head">
              <p className="section-index">01 / 接入治理</p>
              <h2>复杂留在平台内部，<br />清晰留给每一次调用。</h2>
              <p>统一协议、稳定模型别名、请求级用量解释和可追溯账单，让产品代码与上游变化保持距离。</p>
            </div>
          </Reveal>
          <div className="capability-grid">
            <Reveal className="capability-card capability-card--primary">
              <p className="card-kicker">PUBLIC MODEL ALIAS</p>
              <h3>公开模型别名保持稳定</h3>
              <p>业务代码使用公共别名，具体可用模型与能力以模型广场实时列表为准。</p>
              <pre className="code-card"><code><span>POST</span> /v1/chat/completions{"\n\n"}{"{"}{"\n"}&nbsp;&nbsp;<b>&quot;model&quot;</b>: <em>&quot;your-model-id&quot;</em>,{"\n"}&nbsp;&nbsp;<b>&quot;stream&quot;</b>: <em>true</em>{"\n"}{"}"}</code></pre>
            </Reveal>
            <Reveal className="capability-card">
              <p className="card-kicker">REQUEST TRACE</p>
              <h3>调用过程可以回看</h3>
              <p>请求状态、模型、Token 用量与费用快照形成同一条记录。</p>
              <div className="trace-list" aria-label="调用链字段示意">
                <div><span>request</span><b>request_id</b></div>
                <div><span>model</span><b>public alias</b></div>
                <div><span>status</span><b className="signal-text">completed</b></div>
              </div>
            </Reveal>
            <Reveal className="capability-card">
              <p className="card-kicker">ACCESS CONTROL</p>
              <h3>密钥与消费边界清晰</h3>
              <p>API Key 仅在创建时展示；余额、风险状态与调用权限共同约束请求。</p>
              <div className="control-mark"><span>KEY</span><i /><span>GATE</span><i /><span>MODEL</span></div>
            </Reveal>
          </div>
        </section>

        <section className="shell section" id="how-it-works">
          <Reveal>
            <div className="section-head">
              <p className="section-index">02 / 三步接入</p>
              <h2>从注册到第一次调用，<br />只需要三步。</h2>
              <p>没有商务对接、没有等待审核，注册后即可自助完成全部接入。</p>
            </div>
          </Reveal>
          <div className="steps-grid">
            <Reveal className="step-card">
              <span className="step-card__num">01</span>
              <h3>创建 API Key</h3>
              <p>注册账号，在控制台创建密钥。密钥仅在创建时展示一次，可随时吊销重建。</p>
            </Reveal>
            <Reveal className="step-card">
              <span className="step-card__num">02</span>
              <h3>选择公共模型别名</h3>
              <p>在模型广场按能力挑选模型，业务代码只引用稳定的公共别名，与上游变化隔离。</p>
            </Reveal>
            <Reveal className="step-card">
              <span className="step-card__num">03</span>
              <h3>发起第一次调用</h3>
              <p>兼容 OpenAI SDK，改一行接入地址与密钥即可跑通。</p>
              <pre className="step-card__code"><code>POST /v1/chat/completions</code></pre>
            </Reveal>
          </div>
        </section>

        <section className="section section--models" id="models">
          <div className="shell">
            <Reveal>
              <div className="section-head">
                <p className="section-index">03 / 模型生态</p>
                <h2>按能力选择模型，<br />不再为接口差异分心。</h2>
                <p>以下为国内模型生态预览。接入状态、公共别名和具体能力以控制台模型广场的实时列表为准。</p>
              </div>
            </Reveal>
            <div className="model-grid">{models.map((model) => <Reveal key={model.name}><ModelCard model={model} /></Reveal>)}</div>
            <a className="section-link" href="/models/">查看模型广场 <ArrowRight aria-hidden="true" /></a>
          </div>
        </section>

        <section className="shell section" id="console">
          <Reveal>
            <div className="section-head">
              <p className="section-index">04 / 控制平面</p>
              <h2>调用、用量与账单，<br />在同一处看清。</h2>
              <p>控制台集中呈现账户余额、模型权限、请求状态与账单明细，所有入口与真实产品路由保持一致。</p>
            </div>
          </Reveal>
          <Reveal className="console-preview">
            <div className="console-preview__bar"><span>UNAAPI / SECURE WORKSPACE</span><a href="/console/">打开控制台 <ArrowRight aria-hidden="true" /></a></div>
            <div className="console-preview__body">
              <aside className="console-sidebar" aria-label="控制台预览导航">
                <strong>UnaAPI</strong><span className="active">概览</span><span>模型广场</span><span>API Key</span><span>调用日志</span><span>账单明细</span><span>账户设置</span>
              </aside>
              <div className="console-main">
                <p className="console-kicker">CONTROL PLANE</p><h3>控制台概览</h3>
                <div className="console-stats"><div><span>账户与余额</span><b>可控</b></div><div><span>请求与用量</span><b>可查</b></div><div><span>模型与权限</span><b>清晰</b></div></div>
                <div className="console-table" role="table" aria-label="请求日志预览">
                  <div className="console-row console-row--head" role="row"><span>公共模型</span><span>状态</span><span>用量记录</span><span>追踪</span></div>
                  <div className="console-row" role="row"><span>model-alias</span><b>成功</b><span>Token 用量</span><span>已记录</span></div>
                  <div className="console-row" role="row"><span>model-alias</span><b>成功</b><span>请求状态</span><span>已记录</span></div>
                  <div className="console-row" role="row"><span>model-alias</span><b>成功</b><span>费用快照</span><span>已记录</span></div>
                </div>
              </div>
            </div>
          </Reveal>
        </section>

        <section className="cta-section" id="start">
          <div className="shell cta-section__inner">
            <p className="eyebrow">UNAAPI</p>
            <h2>从第一条清晰的模型调用开始。</h2>
            <a className="button button--primary" href="/register/">立即接入 <ArrowRight aria-hidden="true" /></a>
          </div>
        </section>

        <footer className="site-footer">
          <div className="shell">
            <div className="footer-top">
              <div className="footer-brand"><BrandLogo /><p>国内 AI 模型统一接入平台。</p></div>
              <div className="footer-column"><strong>产品</strong><a href="/models/">模型广场</a><a href="/console/">控制台</a><a href="/register/">立即接入</a></div>
              <div className="footer-column"><strong>开发者</strong><a href="/docs/">开发文档</a><a href="/docs/getting-started/">快速开始</a><a href="/console/playground/">Playground</a></div>
              <div className="footer-column"><strong>服务与政策</strong><a href="/legal/user-agreement.html">用户协议</a><a href="/legal/privacy-policy.html">隐私政策</a><a href="/legal/recharge-agreement.html">用户充值协议</a></div>
            </div>
            <div className="company-info">
              <div><strong>河南熙宛通讯科技有限公司</strong><span>Una 品牌运营主体</span><span>服务邮箱：<a href="mailto:service@unaapi.com">service@unaapi.com</a></span><span>商务合作：<a href="mailto:business@unaapi.com">business@unaapi.com</a></span></div>
              <div><span>ICP备案：办理准备中，取得后公示</span><span>公安备案：待网站备案完成后依法办理</span><span>© 2026 Una. All rights reserved. · 简体中文</span></div>
            </div>
          </div>
        </footer>
      </main>
    </>
  );
}
