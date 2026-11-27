import { SettingsClient } from "@/components/governance/settings-client";
import { PageFrame, PermissionBadge } from "@/components/page-frame";
import { StepUpDialog } from "@/components/step-up-dialog";
import { requireAdminPrincipal } from "@/lib/session";
export default async function SettingsPage() {
  const principal = await requireAdminPrincipal("admin");
  return (
    <PageFrame
      eyebrow="SECURITY GOVERNANCE"
      title="管理员设置"
      description="管理密码、MFA、恢复码与管理员角色；最后一个 active admin 始终受保护。"
      actions={
        <>
          <PermissionBadge role="admin" />
          <StepUpDialog triggerLabel="验证设置权限" />
        </>
      }
    >
      <SettingsClient principalID={principal.user_id} />
    </PageFrame>
  );
}
