import { ModelsClient } from "@/components/models/models-client";
import { PageFrame } from "@/components/page-frame";
import { requireAdminPrincipal } from "@/lib/session";

export default async function ModelsPage() {
  const principal = await requireAdminPrincipal();
  return <PageFrame title="模型与价格" description="查看可调用模型、售价、成本及预计毛利"><ModelsClient role={principal.role} /></PageFrame>;
}
