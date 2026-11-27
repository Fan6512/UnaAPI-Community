import Link from "next/link";

export default function NotFound() {
  return (
    <main className="error-page">
      <span className="eyebrow">404</span>
      <h1>页面不存在</h1>
      <p>该地址不存在或已被移动。</p>
      <Link className="button button--dark compact" href="/console">返回控制台</Link>
    </main>
  );
}