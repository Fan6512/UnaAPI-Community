import Link from "next/link";
import { FileQuestion } from "lucide-react";
import { adminPath } from "@/lib/paths";

export default function NotFound() {
  return (
    <main className="status-page">
      <section className="status-card" aria-labelledby="not-found-title">
        <span className="status-card__icon status-card__icon--muted">
          <FileQuestion aria-hidden="true" />
        </span>
        <p className="kicker">404 / NOT FOUND</p>
        <h1 id="not-found-title">页面不存在</h1>
        <p>请求的管理页面不存在，或你没有权限访问该资源。</p>
        <Link className="button button--primary" href={adminPath("/dashboard")}>
          返回总览
        </Link>
      </section>
    </main>
  );
}
