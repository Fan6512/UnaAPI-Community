import { cookies } from "next/headers";
import { redirect } from "next/navigation";
import { DashboardShell } from "@/components/dashboard-shell";
import { PlaygroundShell } from "@/components/playground-shell";
import { forwardMe, readUser } from "@/lib/auth-proxy";
import { getCatalogModels } from "@/lib/model-catalog";

export const dynamic = "force-dynamic";

export default async function PlaygroundPage({ searchParams }: { searchParams: Promise<{ model?: string | string[] }> }) {
  const store = await cookies();
  const accessToken = store.get("una_access")?.value;
  if (!accessToken) redirect("/api/auth/session?return=/console/playground");

  try {
    const { response, payload } = await forwardMe(accessToken);
    if (response.status === 401 || response.status === 403) redirect("/api/auth/session?return=/console/playground");
    if (!response.ok || !readUser(payload)) throw new Error("session unavailable");
  } catch (error) {
    if (error && typeof error === "object" && "digest" in error) throw error;
    throw new Error("认证服务暂时不可用，请稍后重试。");
  }

  let models: { model: string; display_name: string }[] = [];
  let initialError = "";
  try {
    const catalog = await getCatalogModels();
    models = catalog
      .filter((item) => item.playground_supported && item.api_format === "openai")
      .map(({ model, display_name }) => ({ model, display_name }));
  } catch {
    initialError = "模型目录暂时不可用，请稍后重试。";
  }

  const query = await searchParams;
  const requestedModel = typeof query.model === "string" ? query.model : "";
  const initialModel = models.some((item) => item.model === requestedModel) ? requestedModel : models[0]?.model ?? "";

  return (
    <DashboardShell active="playground">
      <div className="dashboard__content playground-content">
        <PlaygroundShell models={models} initialModel={initialModel} initialError={initialError} />
      </div>
    </DashboardShell>
  );
}