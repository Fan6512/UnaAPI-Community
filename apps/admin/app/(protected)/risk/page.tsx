import { RiskClient } from "@/components/governance/risk-client";
import { PageFrame, PermissionBadge } from "@/components/page-frame";
import { requireAdminPrincipal } from "@/lib/session";
export default async function RiskPage() {
  const principal = await requireAdminPrincipal();
  return (
    <PageFrame
      eyebrow="RISK OPERATIONS"
      title="风控处置"
      description="受理、转派、解决或驳回风险事件；资源版本防止并发覆盖。"
      actions={<PermissionBadge role={principal.role} />}
    >
      <RiskClient role={principal.role} />
    </PageFrame>
  );
}
