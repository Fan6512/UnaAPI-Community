import { Activity, Fingerprint, ShieldCheck } from "lucide-react";
import { PageFrame, PermissionBadge } from "@/components/page-frame";
import { ShellLegend } from "@/components/admin-shell";
import { requireAdminPrincipal } from "@/lib/session";

export default async function DashboardPage() {
  const principal = await requireAdminPrincipal();
  return (
    <PageFrame eyebrow="OPERATIONS OVERVIEW" title="管理总览" description="只呈现可验证的系统状态、风险信号和待处理事项。">
      <section className="overview-grid">
        <article className="overview-card overview-card--primary"><span><ShieldCheck /></span><p>认证状态</p><h2>MFA 已验证</h2><small>当前管理会话已通过独立认证边界</small></article>
        <article className="overview-card"><span><Fingerprint /></span><p>当前权限</p><h2>{principal.role === "admin" ? "Administrator" : "Viewer"}</h2><PermissionBadge role={principal.role} /></article>
        <article className="overview-card"><span><Activity /></span><p>会话保证级别</p><h2>{principal.assurance === "step_up" ? "Step-up" : "MFA"}</h2><small>敏感写操作会再次校验 5 分钟新鲜度</small></article>
      </section>
      <section className="overview-board">
        <div><p className="kicker">WORK QUEUE</p><h2>当前没有伪造的运营数据</h2><p>各模块将在对应 Business API 管理契约完成后直接展示权威数据。空状态不会使用演示数字或本地假数据。</p></div>
        <ol><li><span>01</span>模型与价格修订</li><li><span>02</span>渠道同步与异常</li><li><span>03</span>风险事件与审计</li></ol>
      </section>
      <ShellLegend />
    </PageFrame>
  );
}
