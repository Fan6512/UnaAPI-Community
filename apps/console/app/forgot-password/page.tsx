import { AuthShell } from "@/components/auth-shell";
import { ForgotPasswordForm } from "@/components/forgot-password-form";

export default function ForgotPasswordPage() {
  return (
    <AuthShell eyebrow="ACCOUNT RECOVERY" title="找回登录密码" description="输入注册邮箱，我们会发送一次性密码重置链接。">
      <ForgotPasswordForm />
    </AuthShell>
  );
}
