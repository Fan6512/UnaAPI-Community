import type { ReactNode } from "react";

// 官网内容默认可见，避免无脚本、截图和快速滚动场景出现整段空白。
export function Reveal({ children, className = "" }: { children: ReactNode; className?: string }) {
  return <div className={`reveal reveal--visible ${className}`}>{children}</div>;
}
