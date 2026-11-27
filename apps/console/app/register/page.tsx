import { AuthShell } from "@/components/auth-shell";
import { RegisterForm } from "@/components/register-form";
import { Suspense } from "react";

export default function RegisterPage() {
  return <AuthShell eyebrow="GET STARTED" title="创建 UnaAPI 账号" description="注册后即可进入控制台；平台不赠送公开测试余额。">
    {/* 邀请码从浏览器查询参数读取，静态页面需在 Suspense 内完成客户端接管。 */}
    <Suspense><RegisterForm /></Suspense>
  </AuthShell>;
}
