import { businessApiUrl } from "@/lib/auth-proxy";
import {
  readCatalogDetailPayload,
  readCatalogListPayload,
  type CatalogModel,
} from "@/lib/model-types";

const maxCatalogResponseBytes = 512 * 1024;

export type ModelCatalogFailure = "not_found" | "unavailable";

export class ModelCatalogError extends Error {
  constructor(readonly kind: ModelCatalogFailure) {
    super(kind === "not_found" ? "模型不存在" : "模型目录暂时不可用");
    this.name = "ModelCatalogError";
  }
}

export async function getCatalogModels(): Promise<CatalogModel[]> {
  const response = await requestCatalog("/api/v1/models");
  if (!response.ok) throw new ModelCatalogError("unavailable");
  const payload = await readJSON(response);
  const models = readCatalogListPayload(payload);
  if (models === null) throw new ModelCatalogError("unavailable");
  return models;
}

export async function getCatalogModel(model: string): Promise<CatalogModel> {
  const response = await requestCatalog(`/api/v1/models/${encodeURIComponent(model)}`);
  if (response.status === 404) throw new ModelCatalogError("not_found");
  if (!response.ok) throw new ModelCatalogError("unavailable");
  const payload = await readJSON(response);
  const item = readCatalogDetailPayload(payload);
  if (!item || item.model !== model) throw new ModelCatalogError("unavailable");
  return item;
}

async function requestCatalog(path: string): Promise<Response> {
  try {
    const base = businessApiUrl.replace(/\/+$/, "");
    return await fetch(`${base}${path}`, {
      headers: { accept: "application/json", "x-client": "una-console" },
      cache: "no-store",
      signal: AbortSignal.timeout(5_000),
    });
  } catch {
    // 仅向调用方暴露中性状态，不附带服务端地址或底层网络错误。
    throw new ModelCatalogError("unavailable");
  }
}

async function readJSON(response: Response): Promise<unknown> {
  const declaredLength = Number(response.headers.get("content-length"));
  if (Number.isFinite(declaredLength) && declaredLength > maxCatalogResponseBytes) return null;
  try {
    const body = await response.text();
    if (new TextEncoder().encode(body).byteLength > maxCatalogResponseBytes) return null;
    return JSON.parse(body) as unknown;
  } catch {
    return null;
  }
}
