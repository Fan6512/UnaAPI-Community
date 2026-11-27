import { UsersClient } from "@/components/users/users-client";
import { PageFrame, PermissionBadge } from "@/components/page-frame";
import { requireAdminPrincipal } from "@/lib/session";
export default async function UsersPage() {
  const principal = await requireAdminPrincipal();
  return (
    <PageFrame
      eyebrow="IDENTITY AUTHORITY"
      title="用户与钱包"
      description="统一管理账户状态、角色、会话失效、API Key 元数据和不可绕过的钱包账本。"
      actions={<PermissionBadge role={principal.role} />}
    >
      <UsersClient role={principal.role} />
    </PageFrame>
  );
}
