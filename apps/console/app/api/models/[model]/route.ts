import { consoleJSON } from "@/lib/auth-proxy";
import { getCatalogModel, ModelCatalogError } from "@/lib/model-catalog";

export const dynamic = "force-dynamic";

export async function GET(_request: Request, context: { params: Promise<{ model: string }> }) {
  const { model } = await context.params;
  try {
    const item = await getCatalogModel(model);
    return consoleJSON({ data: item }, 200);
  } catch (error) {
    if (error instanceof ModelCatalogError && error.kind === "not_found") {
      return consoleJSON({ code: "MODEL_NOT_FOUND", message: "模型不存在" }, 404);
    }
    return consoleJSON({ code: "SERVICE_UNAVAILABLE", message: "模型目录暂时不可用" }, 503);
  }
}
