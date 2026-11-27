import { TasksClient } from "@/components/governance/tasks-client";
import { PageFrame, PermissionBadge } from "@/components/page-frame";
import { requireAdminPrincipal } from "@/lib/session";
export default async function TasksPage() {
  const principal = await requireAdminPrincipal();
  return (
    <PageFrame
      eyebrow="WORKER OPERATIONS"
      title="异步任务"
      description="只展示 Business API 已证明支持的 outbox 查询与 dead-letter 重试。"
      actions={<PermissionBadge role={principal.role} />}
    >
      <TasksClient role={principal.role} />
    </PageFrame>
  );
}
