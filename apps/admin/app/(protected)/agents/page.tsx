import { PageFrame } from "@/components/page-frame";
import { AgentsClient } from "@/components/referral/agents-client";
import { requireAdminPrincipal } from "@/lib/session";

export const metadata = { title: "代理管理 — UnaAPI Admin" };

export default async function AgentsPage() {
  await requireAdminPrincipal("admin");
  return (
    <PageFrame
      eyebrow="REFERRAL / AGENTS"
      title="代理管理"
      description="查看当前代理资料、邀请码与状态。仅展示已启用的读取能力。"
    >
      <AgentsClient />
    </PageFrame>
  );
}
