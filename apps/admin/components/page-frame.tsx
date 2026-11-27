import type { ReactNode } from "react";
import { ArrowUpRight, DatabaseZap } from "lucide-react";

export function PageFrame({ eyebrow, title, description, actions, children }: { eyebrow?: string; title: string; description: string; actions?: ReactNode; children: ReactNode }) {
  return (
    <div className="admin-page">
      <header className="page-heading">
        <div>{eyebrow && <p className="kicker">{eyebrow}</p>}<h1>{title}</h1><p>{description}</p></div>
        {actions && <div className="page-heading__actions">{actions}</div>}
      </header>
      {children}
    </div>
  );
}

export function EmptyState({ title, description, note }: { title: string; description: string; note: string }) {
  return (
    <section className="empty-state" aria-labelledby={`empty-${title}`}>
      <span className="empty-state__icon"><DatabaseZap aria-hidden="true" /></span>
      <p className="kicker">AUTHORITATIVE DATA ONLY</p>
      <h2 id={`empty-${title}`}>{title}</h2>
      <p>{description}</p>
      <div className="empty-state__note"><ArrowUpRight aria-hidden="true" />{note}</div>
    </section>
  );
}

export function PermissionBadge({ role }: { role: "viewer" | "admin" }) {
  return <span className={`permission-badge permission-badge--${role}`}>{role === "admin" ? "ADMIN + STEP-UP" : "VIEWER READ"}</span>;
}
