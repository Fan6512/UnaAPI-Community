import Link from "next/link";
import { AlertTriangle, RotateCcw } from "lucide-react";

export default function ServiceUnavailablePage() {
  return (
    <main className="status-page">
      <section className="status-card" aria-labelledby="service-unavailable-title">
        <span className="status-card__icon"><AlertTriangle aria-hidden="true" /></span>
        <p className="kicker">CONTROL PLANE / DEGRADED</p>
        <h1 id="service-unavailable-title">管理服务暂时不可用</h1>
        <p>认证状态未被猜测或降级。请稍后重试，若问题持续请检查 Business API 与内部网络。</p>
        <Link className="button button--primary" href="/dashboard"><RotateCcw aria-hidden="true" />重新连接</Link>
      </section>
    </main>
  );
}
