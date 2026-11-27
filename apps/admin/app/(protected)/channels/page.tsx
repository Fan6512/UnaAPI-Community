import { ChannelsClient } from "@/components/channels/channels-client";
import { PageFrame } from "@/components/page-frame";
import { requireAdminPrincipal } from "@/lib/session";

export default async function ChannelsPage() {
  const principal = await requireAdminPrincipal();
  return (
    <PageFrame
      title="渠道管理"
      description="管理供应商的连接和 API Key"
    >
      <ChannelsClient role={principal.role} />
    </PageFrame>
  );
}
