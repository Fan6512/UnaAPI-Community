import type { ReactNode } from "react";
import { ShieldCheck } from "lucide-react";
import { AdminBrand } from "@/components/admin-brand";

export function AuthFrame({ title, description, children }: { title: string; description: string; children: ReactNode }) {
  return (
    <main className="auth-layout">
      <section className="auth-context" aria-label="UnaAPI 管理安全说明">
        <AdminBrand />
        <div className="auth-context__copy">
          <p className="kicker">QUIET INTELLIGENCE / 02</p>
          <h1>清晰地看见系统，克制地改变系统。</h1>
          <p>独立认证、分级权限、逐次审计。所有敏感操作都必须有明确身份、原因与可追溯结果。</p>
        </div>
        <div className="auth-context__signal">
          <ShieldCheck aria-hidden="true" />
          <span><strong>Admin boundary active</strong>用户会话与管理会话完全隔离</span>
        </div>
      </section>
      <section className="auth-workspace">
        <div className="auth-card">
          <header>
            <p className="kicker">UNAAPI ADMIN</p>
            <h2>{title}</h2>
            <p>{description}</p>
          </header>
          {children}
        </div>
      </section>
    </main>
  );
}
