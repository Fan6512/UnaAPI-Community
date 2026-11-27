import { LogsClient } from "@/components/logs/logs-client";
import { PageFrame, PermissionBadge } from "@/components/page-frame";
import { requireAdminPrincipal } from "@/lib/session";
export default async function LogsPage() {
  const principal = await requireAdminPrincipal();
  return (
    <PageFrame
      eyebrow="OPERATIONS LEDGER"
      title="请求与异常日志"
      description="基于不可变价格快照解释收入、成本与毛利；所有查询均受时间窗、页大小和字段级脱敏约束。"
      actions={<PermissionBadge role={principal.role} />}
    >
      <LogsClient />
    </PageFrame>
  );
}
