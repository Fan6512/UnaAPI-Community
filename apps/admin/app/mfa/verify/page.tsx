import type { Metadata } from "next";
import { AuthFrame } from "@/components/auth-frame";
import { MFAVerificationForm } from "@/components/auth-forms";
import { requireAdminChallenge } from "@/lib/challenge";

export const metadata: Metadata = { title: "安全验证" };

export default async function MFAVerificationPage() {
  await requireAdminChallenge();
  return <AuthFrame title="完成安全验证" description="输入当前动态口令，或使用一个尚未消费的恢复码。"><MFAVerificationForm /></AuthFrame>;
}
