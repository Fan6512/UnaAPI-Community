import { AuthShell } from "@/components/auth-shell";
import { ResetPasswordForm } from "@/components/reset-password-form";

export default async function ResetPasswordPage({ searchParams }: { searchParams: Promise<{ token?: string | string[] }> }) {
  const value = (await searchParams).token;
  const token = typeof value === "string" ? value : "";
  return (
    <AuthShell eyebrow="ACCOUNT RECOVERY" title="设置新密码" description="重置链接仅可使用一次，完成后所有旧登录状态都会失效。">
      <ResetPasswordForm token={token} />
    </AuthShell>
  );
}
