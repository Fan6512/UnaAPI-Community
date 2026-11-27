import { cookies } from "next/headers";
import { redirect } from "next/navigation";
import { DashboardShell } from "@/components/dashboard-shell";
import { ModelsClient } from "@/components/models-client";
import { getCatalogModels } from "@/lib/model-catalog";
import type { CatalogModel } from "@/lib/model-types";

export const dynamic = "force-dynamic";

export default async function ConsoleModelsPage() {
  const store = await cookies();
  const accessToken = store.get("una_access")?.value;
  if (!accessToken) redirect("/api/auth/session?return=/console/models");

  let initialModels: CatalogModel[] = [];
  let initialError = "";
  try {
    initialModels = await getCatalogModels();
  } catch {
    initialError = "模型目录加载失败，请稍后重试。";
  }

  return (
    <DashboardShell active="models">
      <div className="dashboard__content">
        <ModelsClient initialModels={initialModels} initialError={initialError} />
      </div>
    </DashboardShell>
  );
}
