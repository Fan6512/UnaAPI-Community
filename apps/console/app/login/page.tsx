import { AuthShell } from "@/components/auth-shell";
import { LoginForm } from "@/components/login-form";

export default async function LoginPage({ searchParams }: { searchParams: Promise<{ password_changed?: string }> }) {
  const params = await searchParams;
  const notice = params.password_changed === "1" ? "密码已更新，所有旧登录状态均已失效，请使用新密码登录。" : "";
  return <AuthShell eyebrow="WELCOME BACK" title="登录 UnaAPI" description="进入控制台，管理密钥、用量与账单。"><LoginForm notice={notice} /></AuthShell>;
}
