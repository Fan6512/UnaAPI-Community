"use client";

import Link from "next/link";
import { usePathname } from "next/navigation";
import { useEffect, useState, type ReactNode } from "react";

export function DocsShell({
  active,
  title,
  description,
  children,
}: {
  active: "overview" | "getting-started" | "mobile";
  title: string;
  description: string;
  children: ReactNode;
}) {
  const pathname = usePathname();
  const [hash, setHash] = useState("");

  useEffect(() => {
    const sync = () => setHash(window.location.hash);
    sync();
    window.addEventListener("hashchange", sync);
    return () => window.removeEventListener("hashchange", sync);
  }, []);

  const anchorClass = (href: string) => (pathname + hash === href ? "active" : "");

  return (
    <main className="docs-shell">
      <header className="public-header docs-header">
        <Link className="public-brand" href="/docs">UnaAPI Docs</Link>
        <nav aria-label="文档顶部导航"><Link href="/models">模型广场</Link><Link className="button button--dark compact" href="/login">登录控制台</Link></nav>
      </header>
      <div className="docs-layout">
        <aside className="docs-nav" aria-label="文档目录">
          <strong>接入文档</strong>
          <Link className={active === "overview" && !hash ? "active" : ""} href="/docs">概览</Link>
          <Link className={active === "getting-started" && !hash ? "active" : ""} href="/docs/getting-started">快速开始</Link>
          <Link className={active === "mobile" && !hash ? "active" : ""} href="/docs/mobile">移动端接入</Link>
          <Link className={anchorClass("/docs/getting-started#errors")} href="/docs/getting-started#errors">错误处理</Link>
          <Link className={anchorClass("/docs/getting-started#security")} href="/docs/getting-started#security">安全注意</Link>
          <Link className={anchorClass("/docs/mobile#mobile-errors")} href="/docs/mobile#mobile-errors">移动端错误处理</Link>
        </aside>
        <article className="docs-content">
          <header><span className="eyebrow">DEVELOPER GUIDE</span><h1>{title}</h1><p>{description}</p></header>
          {children}
        </article>
      </div>
    </main>
  );
}

export function CodeBlock({ children, label }: { children: string; label: string }) {
  return <div className="docs-code"><div>{label}</div><pre><code>{children}</code></pre></div>;
}

export function CodeTabs({ tabs }: { tabs: { label: string; code: string }[] }) {
  const [current, setCurrent] = useState(0);
  return (
    <div className="docs-code docs-code--tabs">
      <div className="docs-code__tabbar" role="tablist">
        {tabs.map((tab, i) => (
          <button
            key={tab.label}
            role="tab"
            aria-selected={i === current}
            className={i === current ? "active" : ""}
            onClick={() => setCurrent(i)}
            type="button"
          >
            {tab.label}
          </button>
        ))}
      </div>
      <pre><code>{tabs[current].code}</code></pre>
    </div>
  );
}
