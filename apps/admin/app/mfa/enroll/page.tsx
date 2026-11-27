import type { Metadata } from "next";
import { AuthFrame } from "@/components/auth-frame";
import { MFAEnrollmentForm } from "@/components/auth-forms";
import { requireAdminChallenge } from "@/lib/challenge";

export const metadata: Metadata = { title: "绑定动态口令" };

export default async function MFAEnrollmentPage() {
  await requireAdminChallenge();
  return <AuthFrame title="绑定动态口令" description="Secret 只在本次绑定中显示；确认后请立即保存一次性恢复码。"><MFAEnrollmentForm /></AuthFrame>;
}
