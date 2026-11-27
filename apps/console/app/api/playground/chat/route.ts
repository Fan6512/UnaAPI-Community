import { NextRequest, NextResponse } from "next/server";
import { forwardMe, isSameOriginRequest } from "@/lib/auth-proxy";
import { getCatalogModel, ModelCatalogError } from "@/lib/model-catalog";

export const dynamic = "force-dynamic";
export const runtime = "nodejs";

const requestFields = ["api_key", "model", "prompt"] as const;
const maxGatewayResponseBytes = 1024 * 1024;

export async function POST(request: NextRequest) {
  if (!isSameOriginRequest(request)) {
    return noStore({ code: "INVALID_ORIGIN", message: "请求来源校验失败" }, 403);
  }

  const accessToken = request.cookies.get("una_access")?.value;
  if (!accessToken) return noStore({ code: "INVALID_TOKEN", message: "登录已过期" }, 401);

  let body: unknown;
  try {
    body = await request.json();
  } catch {
    return noStore({ code: "VALIDATION_ERROR", message: "请求格式不正确" }, 400);
  }
  const input = readPlaygroundRequest(body);
  if (!input) return noStore({ code: "VALIDATION_ERROR", message: "请求参数不正确" }, 400);

  try {
    const session = await forwardMe(accessToken);
    if (session.response.status === 401 || session.response.status === 403) {
      return noStore({ code: "INVALID_TOKEN", message: "登录已过期" }, 401);
    }
    if (!session.response.ok) return noStore({ code: "SERVICE_UNAVAILABLE", message: "认证服务暂时不可用" }, 503);
  } catch {
    return noStore({ code: "SERVICE_UNAVAILABLE", message: "认证服务暂时不可用" }, 503);
  }

  try {
    const catalogModel = await getCatalogModel(input.model);
    if (!catalogModel.playground_supported || catalogModel.api_format !== "openai") {
      return noStore({ code: "MODEL_UNAVAILABLE", message: "模型当前不可用于在线测试" }, 400);
    }
  } catch (error) {
    if (error instanceof ModelCatalogError && error.kind === "not_found") {
      return noStore({ code: "MODEL_UNAVAILABLE", message: "模型当前不可用于在线测试" }, 400);
    }
    return noStore({ code: "SERVICE_UNAVAILABLE", message: "模型目录暂时不可用" }, 503);
  }

  const endpoint = readGatewayEndpoint();
  if (!endpoint) return noStore({ code: "SERVICE_UNAVAILABLE", message: "在线测试暂时不可用" }, 503);

  try {
    // raw key 仅进入本次服务端 Authorization 请求，不写日志、不回显，也不进入 URL。
    const response = await fetch(endpoint, {
      method: "POST",
      headers: {
        accept: "application/json",
        authorization: `Bearer ${input.api_key}`,
        "content-type": "application/json",
      },
      body: JSON.stringify({
        model: input.model,
        messages: [{ role: "user", content: input.prompt }],
        stream: false,
      }),
      cache: "no-store",
      referrerPolicy: "no-referrer",
      signal: AbortSignal.timeout(60_000),
    });

    if (!response.ok) return gatewayError(response);
    const payload = await readBoundedJSON(response);
    const text = readCompletionText(payload);
    if (text === null) return noStore({ code: "INVALID_RESPONSE", message: "模型响应格式不正确" }, 502);
    return noStore({ text }, 200);
  } catch (error) {
    if (error instanceof DOMException && error.name === "TimeoutError") {
      return noStore({ code: "GATEWAY_TIMEOUT", message: "模型响应超时，请稍后重试" }, 504);
    }
    return noStore({ code: "SERVICE_UNAVAILABLE", message: "在线测试暂时不可用" }, 503);
  }
}

type PlaygroundRequest = { api_key: string; model: string; prompt: string };

function readPlaygroundRequest(value: unknown): PlaygroundRequest | null {
  if (!value || typeof value !== "object" || Array.isArray(value)) return null;
  const record = value as Record<string, unknown>;
  const keys = Object.keys(record);
  if (keys.length !== requestFields.length || !keys.every((key) => requestFields.includes(key as (typeof requestFields)[number]))) return null;

  const apiKey = record.api_key;
  const model = record.model;
  const prompt = record.prompt;
  if (typeof apiKey !== "string" || apiKey.length < 1 || apiKey.length > 4096 || apiKey.trim() !== apiKey || /[\r\n]/.test(apiKey)) return null;
  if (typeof model !== "string" || model.length < 1 || model.length > 100 || /[\u0000-\u001f\u007f]/.test(model)) return null;
  if (typeof prompt !== "string" || prompt.trim().length < 1 || prompt.length > 20_000) return null;
  return { api_key: apiKey, model, prompt };
}

function readGatewayEndpoint(): string | null {
  const configured = process.env.UNA_API_BASE_URL?.trim();
  if (!configured) return null;
  try {
    const url = new URL(configured);
    if ((url.protocol !== "http:" && url.protocol !== "https:") || url.username || url.password || url.search || url.hash) return null;
    if (url.pathname !== "/" && url.pathname !== "") return null;
    return new URL("/v1/chat/completions", url.origin).toString();
  } catch {
    return null;
  }
}

async function readBoundedJSON(response: Response): Promise<unknown> {
  const declaredLength = Number(response.headers.get("content-length"));
  if (Number.isFinite(declaredLength) && declaredLength > maxGatewayResponseBytes) return null;
  try {
    const body = await response.text();
    if (new TextEncoder().encode(body).byteLength > maxGatewayResponseBytes) return null;
    return JSON.parse(body) as unknown;
  } catch {
    return null;
  }
}

function readCompletionText(payload: unknown): string | null {
  if (!payload || typeof payload !== "object") return null;
  const choices = (payload as { choices?: unknown }).choices;
  if (!Array.isArray(choices) || choices.length < 1) return null;
  const first = choices[0];
  if (!first || typeof first !== "object") return null;
  const message = (first as { message?: unknown }).message;
  if (!message || typeof message !== "object") return null;
  const content = (message as { content?: unknown }).content;
  return typeof content === "string" ? content : null;
}

function gatewayError(response: Response) {
  const status = response.status;
  if (status === 401 || status === 403) return noStore({ code: "API_KEY_REJECTED", message: "API Key 无效或已过期" }, 401);
  if (status === 402) return noStore({ code: "INSUFFICIENT_BALANCE", message: "账户余额不足" }, 402);
  if (status === 429) {
    const retryAfter = response.headers.get("retry-after");
    const headers = retryAfter && /^\d{1,6}$/.test(retryAfter) ? { "Retry-After": retryAfter } : undefined;
    return noStore({ code: "RATE_LIMITED", message: "请求过于频繁，请稍后重试" }, 429, headers);
  }
  if (status >= 400 && status < 500) return noStore({ code: "REQUEST_REJECTED", message: "请求未被模型服务接受" }, 400);
  if (status === 502) return noStore({ code: "BAD_GATEWAY", message: "模型服务暂时不可用" }, 502);
  if (status === 504) return noStore({ code: "GATEWAY_TIMEOUT", message: "模型响应超时，请稍后重试" }, 504);
  return noStore({ code: "SERVICE_UNAVAILABLE", message: "在线测试暂时不可用" }, 503);
}

function noStore(payload: unknown, status: number, extraHeaders?: HeadersInit) {
  return NextResponse.json(payload, {
    status,
    headers: {
      "Cache-Control": "no-store, no-cache, must-revalidate",
      Pragma: "no-cache",
      "Referrer-Policy": "no-referrer",
      "X-Content-Type-Options": "nosniff",
      ...extraHeaders,
    },
  });
}
