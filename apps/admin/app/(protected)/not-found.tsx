import Link from "next/link";
import { FileSearch } from "lucide-react";
import { adminPath } from "@/lib/paths";

export default function ProtectedNotFound() {
  return (
    <div className="admin-page">
      <header className="page-heading">
        <div>
          <p className="kicker">404 / RESOURCE NOT FOUND</p>
          <h1>页面不存在</h1>
          <p>该管理页面不存在，或资源已被移除。</p>
        </div>
      </header>
      <section className="empty-state" aria-labelledby="protected-not-found">
        <span className="empty-state__icon">
          <FileSearch aria-hidden="true" />
        </span>
        <p className="kicker">NOT FOUND</p>
        <h2 id="protected-not-found">找不到该资源</h2>
        <p>请确认 URL 是否正确，或从左侧导航进入已有页面。</p>
        <div className="button-row" style={{ justifyContent: "center" }}>
          <Link className="button button--primary" href={adminPath("/dashboard")}>
            返回总览
          </Link>
        </div>
      </section>
    </div>
  );
}
