import Link from "next/link";
import type { ReactNode } from "react";
import {
  BookOpen,
  Boxes,
  FlaskConical,
  Gift,
  KeyRound,
  LayoutDashboard,
  MoreHorizontal,
  Settings,
  Wallet,
  type LucideIcon,
} from "lucide-react";
import { Brand } from "@/components/brand";
import { LogoutButton } from "@/components/logout-button";

const nav: Array<{ icon: LucideIcon; label: string; href: string; key: string }> = [
  { icon: LayoutDashboard, label: "概览", href: "/console", key: "overview" },
  { icon: KeyRound, label: "API 密钥", href: "/console/keys", key: "keys" },
  { icon: Boxes, label: "模型广场", href: "/console/models", key: "models" },
  { icon: FlaskConical, label: "Playground", href: "/console/playground", key: "playground" },
  { icon: Wallet, label: "账单与充值", href: "/console/billing", key: "billing" },
  { icon: Gift, label: "邀请返利", href: "/console/referral", key: "referral" },
];

const mobileNav = nav.filter((item) => ["overview", "keys", "models", "billing"].includes(item.key));
const mobileMore = [
  { icon: FlaskConical, label: "Playground", href: "/console/playground", key: "playground" },
  { icon: Gift, label: "邀请返利", href: "/console/referral", key: "referral" },
  { icon: Settings, label: "账户设置", href: "/console/account", key: "account" },
  { icon: BookOpen, label: "帮助与文档", href: "/docs", key: "docs" },
] satisfies Array<{ icon: LucideIcon; label: string; href: string; key: string }>;

export function DashboardShell({ active, children }: { active: string; children: ReactNode }) {
  return (
    <main className="dashboard-shell">
      <aside className="sidebar" aria-label="控制台主导航">
        <Brand compact />
        <nav>
          {nav.map((item) => (
            <Link aria-current={active === item.key ? "page" : undefined} className={active === item.key ? "active" : ""} href={item.href} key={item.key}>
              <span aria-hidden="true"><item.icon size={15} strokeWidth={1.9} /></span>
              {item.label}
            </Link>
          ))}
        </nav>
        <div className="sidebar__bottom">
          <Link href="/docs"><span aria-hidden="true"><BookOpen size={15} strokeWidth={1.9} /></span>帮助与文档</Link>
          <Link className={active === "account" ? "active" : ""} href="/console/account"><span aria-hidden="true"><Settings size={15} strokeWidth={1.9} /></span>账户设置</Link>
        </div>
      </aside>
      <section className="dashboard">
        <header className="dashboard__topbar">
          <div><span className="status-dot" />Secure workspace · connected</div>
          <LogoutButton />
        </header>
        {children}
      </section>
      <nav className="mobile-nav" aria-label="控制台移动导航">
        {mobileNav.map((item) => (
          <Link aria-current={active === item.key ? "page" : undefined} className={active === item.key ? "active" : ""} href={item.href} key={item.key}>
            <item.icon size={18} strokeWidth={1.9} aria-hidden="true" />
            <span>{item.label === "API 密钥" ? "密钥" : item.label === "模型广场" ? "模型" : item.label === "账单与充值" ? "账单" : item.label}</span>
          </Link>
        ))}
        <details className={mobileMore.some((item) => item.key === active) ? "active" : ""}>
          <summary><MoreHorizontal size={18} strokeWidth={1.9} aria-hidden="true" /><span>更多</span></summary>
          <div className="mobile-more-panel">
            {mobileMore.map((item) => (
              <Link aria-current={active === item.key ? "page" : undefined} className={active === item.key ? "active" : ""} href={item.href} key={item.key}>
                <item.icon size={17} strokeWidth={1.9} aria-hidden="true" />
                {item.label}
              </Link>
            ))}
            <div className="mobile-more-panel__logout"><LogoutButton /></div>
          </div>
        </details>
      </nav>
    </main>
  );
}
