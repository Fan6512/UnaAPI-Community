import { consoleJSON } from "@/lib/auth-proxy";
import { getCatalogModels } from "@/lib/model-catalog";

export const dynamic = "force-dynamic";

export async function GET() {
  try {
    const models = await getCatalogModels();
    return consoleJSON({ data: models }, 200);
  } catch {
    return consoleJSON({ code: "SERVICE_UNAVAILABLE", message: "模型目录暂时不可用" }, 503);
  }
}
