import type { Metadata } from "next";
import { AuthFrame } from "@/components/auth-frame";
import { LoginForm } from "@/components/auth-forms";

export const metadata: Metadata = { title: "管理员登录" };

export default function LoginPage() {
  return <AuthFrame title="管理员登录" description="密码验证后继续完成独立 MFA，用户端会话不能用于此入口。"><LoginForm /></AuthFrame>;
}
