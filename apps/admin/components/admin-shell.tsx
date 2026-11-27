"use client";

import Link from "next/link";
import { usePathname } from "next/navigation";
import { useState, type ReactNode } from "react";
import {
  Activity, BookOpenCheck, Boxes, CircleDollarSign, FileClock, Gauge, KeyRound,
  ListChecks, LogOut, Menu, Network, Settings, ShieldAlert, Users,
  UserCheck, Wallet, X,
} from "lucide-react";
import { AdminBrand } from "@/components/admin-brand";
import { StepUpDialog } from "@/components/step-up-dialog";
import type { AdminPrincipal } from "@/lib/admin-types";
import { clientIdempotencyKey } from "@/lib/client-idempotency";
import { navigationForRole, type AdminNavKey } from "@/lib/permissions";
import { adminPath } from "@/lib/paths";

const icons: Record<AdminNavKey, typeof Gauge> = {
  dashboard: Gauge,
  models: Boxes,
  channels: Network,
  logs: FileClock,
  users: Users,
  risk: ShieldAlert,
  tasks: ListChecks,
  audit: BookOpenCheck,
  agents: UserCheck,
  withdrawals: Wallet,
  settings: Settings,
};

export function AdminShell({ principal, children }: { principal: AdminPrincipal; children: ReactNode }) {
  const pathname = usePathname();
  const [menuOpen, setMenuOpen] = useState(false);
  const nav = navigationForRole(principal.role);

  async function logout() {
    await fetch(adminPath("/api/auth/logout"), {
      method: "POST",
      credentials: "same-origin",
      headers: { "content-type": "application/json", "x-idempotency-key": clientIdempotencyKey() },
      body: "{}",
    }).catch(() => undefined);
    window.location.assign(adminPath("/login"));
  }

  return (
    <main className="admin-shell">
      <button className="mobile-menu-button" type="button" aria-label="打开导航" aria-expanded={menuOpen} onClick={() => setMenuOpen(true)}><Menu /></button>
      {menuOpen && <button className="mobile-scrim" aria-label="关闭导航" onClick={() => setMenuOpen(false)} />}
      <aside className={`admin-sidebar ${menuOpen ? "admin-sidebar--open" : ""}`} aria-label="管理端主导航">
        <div className="admin-sidebar__brand"><AdminBrand compact /><button className="icon-button sidebar-close" type="button" onClick={() => setMenuOpen(false)} aria-label="关闭导航"><X /></button></div>
        <div className="admin-sidebar__scope"><span className="status-pulse" /><span><strong>CONTROL PLANE</strong>独立管理边界</span></div>
        <nav>
          {nav.map((item) => {
            const Icon = icons[item.key];
            const active = pathname === item.href || pathname.startsWith(`${item.href}/`);
            return <Link className={active ? "active" : ""} aria-current={active ? "page" : undefined} href={item.href} key={item.key} onClick={() => setMenuOpen(false)}><Icon aria-hidden="true" /><span><strong>{item.label}</strong><small>{item.description}</small></span></Link>;
          })}
        </nav>
        <div className="admin-sidebar__footer"><Activity aria-hidden="true" /><span>管理认证已启用<strong>所有写入均需审计</strong></span></div>
      </aside>
      <section className="admin-workspace">
        <header className="admin-topbar">
          <div className="admin-topbar__context"><span><i />UnaAPI 管理中心</span></div>
          <div className="admin-topbar__actions">
            {principal.role === "admin" && <StepUpDialog />}
            <div className="admin-identity"><span>{principal.email.slice(0, 1).toUpperCase()}</span><div><strong>{principal.email}</strong><small>{principal.role === "admin" ? "Administrator" : "Viewer"}</small></div></div>
            <button className="icon-button" type="button" onClick={logout} aria-label="退出管理端"><LogOut /></button>
          </div>
        </header>
        {children}
      </section>
    </main>
  );
}

export function ShellLegend() {
  return <div className="shell-legend"><span><CircleDollarSign />金额始终使用定点数字符串</span><span><KeyRound />Secret 写入后不可回显</span></div>;
}
