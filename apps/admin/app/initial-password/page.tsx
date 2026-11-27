import type { Metadata } from "next";
import { AuthFrame } from "@/components/auth-frame";
import { InitialPasswordForm } from "@/components/auth-forms";
import { requireAdminChallenge } from "@/lib/challenge";

export const metadata: Metadata = { title: "更新初始密码" };

export default async function InitialPasswordPage() {
  await requireAdminChallenge();
  return <AuthFrame title="设置独立管理密码" description="首次登录必须替换初始密码，完成后才能绑定动态口令。"><InitialPasswordForm /></AuthFrame>;
}
