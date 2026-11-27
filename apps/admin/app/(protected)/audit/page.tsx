import { AuditClient } from "@/components/governance/audit-client";
import { PageFrame, PermissionBadge } from "@/components/page-frame";
import { requireAdminPrincipal } from "@/lib/session";
export default async function AuditPage() {
  const principal = await requireAdminPrincipal();
  return (
    <PageFrame
      eyebrow="IMMUTABLE EVIDENCE"
      title="管理审计"
      description="筛选只追加的管理员命令、结果、原因和资源版本；管理 API 不提供删除动作。"
      actions={<PermissionBadge role={principal.role} />}
    >
      <AuditClient />
    </PageFrame>
  );
}
