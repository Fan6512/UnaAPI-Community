import type { CSSProperties } from "react";

const block: CSSProperties = {
  borderRadius: 6,
  background: "var(--line, #dcdfd2)",
  animation: "console-skeleton-pulse 1.6s ease-in-out infinite",
};

function Bar({ width, height, style }: { width: number | string; height: number; style?: CSSProperties }) {
  return <div style={{ ...block, width, height, ...style }} />;
}

export default function ConsoleLoading() {
  return (
    <div
      aria-busy="true"
      aria-label="控制台加载中"
      style={{ minHeight: "100vh", display: "grid", gridTemplateColumns: "220px 1fr", background: "var(--bg, #eeefe9)" }}
    >
      <style>{`@keyframes console-skeleton-pulse{0%,100%{opacity:1}50%{opacity:.45}}@media(prefers-reduced-motion:reduce){[aria-busy=true] div{animation:none!important}}`}</style>

      {/* 深色侧边栏占位 */}
      <aside style={{ background: "var(--surface-dark, #23251d)", padding: "25px 15px", display: "flex", flexDirection: "column", gap: 14 }}>
        <div style={{ display: "flex", alignItems: "center", gap: 10, padding: "0 10px 18px" }}>
          <div style={{ width: 28, height: 28, borderRadius: 8, background: "rgba(255,255,255,.18)" }} />
          <div style={{ width: 84, height: 14, borderRadius: 6, background: "rgba(255,255,255,.18)" }} />
        </div>
        {Array.from({ length: 6 }).map((_, i) => (
          <div key={i} style={{ height: 42, borderRadius: 8, background: i === 0 ? "rgba(247,165,1,.18)" : "rgba(255,255,255,.08)" }} />
        ))}
        <div style={{ marginTop: "auto", height: 42, borderRadius: 8, background: "rgba(255,255,255,.08)" }} />
      </aside>

      <div style={{ minWidth: 0 }}>
        {/* 顶栏占位 */}
        <div style={{ height: 64, background: "var(--surface, #fff)", borderBottom: "1px solid var(--line, #dcdfd2)", display: "flex", alignItems: "center", justifyContent: "space-between", padding: "0 28px" }}>
          <Bar width={140} height={11} />
          <div style={{ width: 29, height: 29, borderRadius: "50%", ...block }} />
        </div>

        {/* 内容区 */}
        <div style={{ padding: "36px clamp(20px,4vw,48px) 60px", maxWidth: 1480, margin: "0 auto" }}>
          {/* 欢迎行 */}
          <div style={{ display: "flex", justifyContent: "space-between", alignItems: "flex-end", marginBottom: 30 }}>
            <div style={{ display: "grid", gap: 10 }}>
              <Bar width={90} height={11} />
              <Bar width={220} height={30} />
              <Bar width={300} height={12} />
            </div>
            <Bar width={132} height={40} style={{ borderRadius: 8 }} />
          </div>

          {/* metric 四卡 */}
          <section style={{ display: "grid", gridTemplateColumns: "repeat(4,1fr)", background: "var(--surface, #fff)", border: "1px solid var(--line, #dcdfd2)", borderRadius: 8, overflow: "hidden", marginBottom: 18 }}>
            {Array.from({ length: 4 }).map((_, i) => (
              <div key={i} style={{ padding: 22, borderRight: i < 3 ? "1px solid var(--line, #dcdfd2)" : 0, display: "grid", gap: 12 }}>
                <Bar width={64} height={10} />
                <Bar width={110} height={26} />
                <Bar width={88} height={9} />
              </div>
            ))}
          </section>

          {/* 面板骨架：图 + 列表 */}
          <section style={{ display: "grid", gridTemplateColumns: "1.4fr 1fr", gap: 18 }}>
            <div style={{ background: "var(--surface, #fff)", border: "1px solid var(--line, #dcdfd2)", borderRadius: 8, padding: 22, display: "grid", gap: 14, alignContent: "start" }}>
              <div style={{ display: "flex", justifyContent: "space-between" }}><Bar width={96} height={13} /><Bar width={84} height={26} style={{ borderRadius: 8 }} /></div>
              <div style={{ ...block, height: 180, borderRadius: 8 }} />
            </div>
            <div style={{ background: "var(--surface, #fff)", border: "1px solid var(--line, #dcdfd2)", borderRadius: 8, padding: 22, display: "grid", gap: 16, alignContent: "start" }}>
              <Bar width={80} height={13} />
              {Array.from({ length: 3 }).map((_, i) => (
                <div key={i} style={{ display: "grid", gridTemplateColumns: "28px 1fr", gap: 12, alignItems: "center" }}>
                  <div style={{ width: 28, height: 28, borderRadius: "50%", ...block }} />
                  <div style={{ display: "grid", gap: 7 }}><Bar width="70%" height={11} /><Bar width="45%" height={9} /></div>
                </div>
              ))}
            </div>
          </section>
        </div>
      </div>
    </div>
  );
}
