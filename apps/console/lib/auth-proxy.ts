import { createHmac, randomUUID } from "node:crypto";
import type { NextRequest } from "next/server";
import { NextResponse } from "next/server";
import type { ZodType } from "zod";

const MAX_BODY_BYTES = 16 * 1024;
const MAX_RESPONSE_BYTES = 256 * 1024;
const REQUEST_TIMEOUT_MS = 8_000;

// Current payment orders use M + 19 digits; retain historical Alipay/WeChat IDs.
const paymentOrderNumber = "(?:M\\d{19}|[AW]\\d{14}[a-f0-9]{16})";
export const paymentOrderNoPattern = new RegExp(`^${paymentOrderNumber}$`);

type AuthTokens = {
  access_token: string;
  refresh_token: string;
  expires_in: number;
};

export type AuthUser = {
  id: string;
  email: string;
  role: string;
  status: string;
  provisioning_status: string;
  created_at: string;
  email_verified_at?: string;
};

export const businessApiUrl = process.env.BUSINESS_API_URL?.trim() || "http://127.0.0.1:8081";

function validatedBusinessApiUrl(): URL {
  const value = new URL(process.env.BUSINESS_API_URL?.trim() || businessApiUrl);
  if (!['http:', 'https:'].includes(value.protocol) || value.username || value.password || value.search || value.hash || value.pathname.replace(/\/+$/, '')) {
    throw new Error('BUSINESS_API_URL must be an origin without credentials, path, query, or hash');
  }
  if (value.hostname === '0.0.0.0' || value.hostname === '::' || !value.hostname) throw new Error('invalid BUSINESS_API_URL host');
  return value;
}

// 只允许 console 转发到这些 business-api 路径。新增 UI 功能时必须同步登记，
// 否则 forward* 会直接抛错——宁可功能报错，也不要让 BFF 变成任意转发代理。
type ConsoleMethod = "GET" | "POST" | "PATCH" | "DELETE";

const allowedConsolePaths = new Map<string, readonly ConsoleMethod[]>([
  ["/api/v1/auth/login", ["POST"]],
  ["/api/v1/auth/logout", ["POST"]],
  ["/api/v1/auth/refresh", ["POST"]],
  ["/api/v1/auth/register", ["POST"]],
  ["/api/v1/auth/registration-code", ["POST"]],
  ["/api/v1/auth/forgot-password", ["POST"]],
  ["/api/v1/auth/reset-password", ["POST"]],
  ["/api/v1/auth/password", ["PATCH"]],
  ["/api/v1/auth/me", ["GET"]],
  ["/api/v1/api-keys", ["GET", "POST"]],
  ["/api/v1/models", ["GET"]],
  ["/api/v1/model-status", ["GET"]],
  ["/api/v1/wallet", ["GET"]],
  ["/api/v1/wallet/transactions", ["GET"]],
  ["/api/v1/wallet/usage", ["GET"]],
  ["/api/v1/referral/me", ["GET"]],
  ["/api/v1/referral/daily-settlements", ["GET"]],
  ["/api/v1/payments/recharge-records", ["GET"]],
  ["/api/v1/payments/methods", ["GET"]],
  ["/api/v1/payments/orders", ["GET", "POST"]],
  ["/api/v1/recharge-code", ["GET", "POST"]],
  ["/api/v1/recharge-code/records", ["GET"]],
  ["/api/v1/public/recharge/resolve", ["POST"]],
  ["/api/v1/public/recharge/orders", ["POST"]],
  ["/api/v1/public/recharge/status", ["POST"]],
]);

const allowedConsoleQueryKeys = new Map<string, readonly string[]>([
  ["/api/v1/wallet/transactions", ["limit", "cursor"]],
  ["/api/v1/wallet/usage", ["limit", "cursor"]],
  ["/api/v1/referral/daily-settlements", ["limit", "cursor"]],
  ["/api/v1/payments/recharge-records", ["limit", "cursor"]],
  ["/api/v1/payments/orders", ["page", "page_size"]],
]);

// 带动态段的路径单独用正则，收窄到实际形态（密钥 id 是 32 位小写 hex）。
const allowedConsolePatterns: readonly { pattern: RegExp; methods: readonly ConsoleMethod[] }[] = [
  { pattern: /^\/api\/v1\/api-keys\/[a-f0-9]{32}$/, methods: ["GET", "DELETE"] },
  { pattern: /^\/api\/v1\/api-keys\/[a-f0-9]{32}\/secret\/consume$/, methods: ["POST"] },
  { pattern: /^\/api\/v1\/models\/[^/]{1,200}$/, methods: ["GET"] },
  { pattern: new RegExp(`^/api/v1/payments/orders/${paymentOrderNumber}$`), methods: ["GET"] },
  { pattern: new RegExp(`^/api/v1/payments/orders/${paymentOrderNumber}/cancel$`), methods: ["POST"] },
];

function isAllowedConsolePath(path: string, method: ConsoleMethod): boolean {
  if (!path.startsWith("/")) return false;
  try {
    const parsed = new URL(path, "http://una-console.internal");
    if (parsed.origin !== "http://una-console.internal" || parsed.hash) return false;
    const pathname = parsed.pathname;
    const methods = allowedConsolePaths.get(pathname);
    if (methods) {
      if (!methods.includes(method)) return false;
      const queryKeys = allowedConsoleQueryKeys.get(pathname) ?? [];
      return [...parsed.searchParams.keys()].every((key) => queryKeys.includes(key));
    }
    if (parsed.search) return false;
    return allowedConsolePatterns.some((entry) => entry.pattern.test(pathname) && entry.methods.includes(method));
  } catch {
    return false;
  }
}

export async function forwardAuth(path: string, body: unknown, request?: NextRequest) {
  if (!isAllowedConsolePath(path, "POST")) throw new Error("console BFF path or method is not allowlisted");
  const headers: Record<string, string> = { "content-type": "application/json", "x-client": "una-console" };
  addSignedClientMetadata(headers, request);
  const response = await fetch(new URL(path, validatedBusinessApiUrl()), {
    method: "POST",
    headers,
    body: JSON.stringify(body),
    cache: "no-store",
    signal: AbortSignal.timeout(REQUEST_TIMEOUT_MS),
  });
  const payload = await readPayload(response);
  return { response, payload: response.ok ? payload : sanitizeError(payload) };
}

// Public recharge never reads auth cookies or forwards browser authorization.
export async function forwardPublicRecharge(operation: "resolve" | "orders" | "status", body: unknown, request: NextRequest) {
  return forwardAuth(`/api/v1/public/recharge/${operation}`, body, request);
}

export async function forwardAuthorized(
  path: string,
  method: ConsoleMethod,
  accessToken: string,
  body?: unknown,
  request?: NextRequest,
) {
  if (!isAllowedConsolePath(path, method)) throw new Error("console BFF path or method is not allowlisted");
  const headers: Record<string, string> = {
    authorization: `Bearer ${accessToken}`,
    "x-client": "una-console",
  };
  if (body !== undefined) headers["content-type"] = "application/json";
  addSignedClientMetadata(headers, request);
  const response = await fetch(new URL(path, validatedBusinessApiUrl()), {
    method,
    headers,
    body: body === undefined ? undefined : JSON.stringify(body),
    cache: "no-store",
    signal: AbortSignal.timeout(REQUEST_TIMEOUT_MS),
  });
  const payload = await readPayload(response);
  return { response, payload: response.ok ? payload : sanitizeError(payload) };
}

// 走同一条 forwardAuthorized 通道，让允许清单/超时/错误脱敏三件事只有一处实现。
export async function forwardMe(accessToken: string) {
  return forwardAuthorized("/api/v1/auth/me", "GET", accessToken);
}

export async function forwardPublicOAuth(path: "/api/v1/auth/wechat/start" | "/api/v1/auth/wechat/callback", query: URLSearchParams, request?: NextRequest) {
  const url = new URL(path, validatedBusinessApiUrl());
  query.forEach((value, key) => { if (["return", "code", "state"].includes(key) && value.length <= 512) url.searchParams.set(key, value); });
  const headers: Record<string, string> = { "x-client": "una-console" };
  addSignedClientMetadata(headers, request);
  const response = await fetch(url, { headers, cache: "no-store", signal: AbortSignal.timeout(REQUEST_TIMEOUT_MS) });
  const payload = await readPayload(response);
  return { response, payload: response.ok ? payload : sanitizeError(payload) };
}

export function parseConsoleQuery<T>(request: NextRequest, schema: ZodType<T>): { data: T } | { response: NextResponse } {
  const parsed = schema.safeParse(Object.fromEntries(request.nextUrl.searchParams.entries()));
  if (!parsed.success) return { response: consoleJSON({ code: "VALIDATION_ERROR", message: "请求参数不符合接口契约" }, 400) };
  return { data: parsed.data };
}

async function readPayload(response: Response): Promise<unknown> {
  const length = Number(response.headers.get("content-length") || "0");
  if (Number.isFinite(length) && length > MAX_RESPONSE_BYTES) return { code: "INVALID_UPSTREAM_RESPONSE", message: "Business API 返回了无效响应" };
  try {
    const reader = response.body?.getReader();
    if (!reader) return await response.json();
    const chunks: Uint8Array[] = []; let total = 0;
    while (true) {
      const part = await reader.read(); if (part.done) break;
      total += part.value.byteLength;
      if (total > MAX_RESPONSE_BYTES) { await reader.cancel(); return { code: "INVALID_UPSTREAM_RESPONSE", message: "Business API 返回了无效响应" }; }
      chunks.push(part.value);
    }
    const bytes = new Uint8Array(total); let offset = 0;
    for (const chunk of chunks) { bytes.set(chunk, offset); offset += chunk.byteLength; }
    return JSON.parse(new TextDecoder().decode(bytes));
  } catch { return { code: "INVALID_UPSTREAM_RESPONSE", message: "Business API 返回了无效响应" }; }
}

// 上游错误只透出 code / message，且截断长度，避免 business-api 的内部细节
// （SQL 片段、堆栈、上游厂商原文）经 BFF 泄漏到浏览器。
function sanitizeError(payload: unknown) {
  if (!payload || typeof payload !== "object") return { code: "UPSTREAM_ERROR", message: "请求失败" };
  const value = payload as { code?: unknown; message?: unknown };
  return {
    code: typeof value.code === "string" ? value.code.slice(0, 80) : "UPSTREAM_ERROR",
    message: typeof value.message === "string" ? value.message.slice(0, 240) : "请求失败",
  };
}

function addSignedClientMetadata(headers: Record<string, string>, request?: NextRequest) {
  if (!request) return;
  const secret = process.env.BFF_METADATA_SECRET?.trim();
  const requestId = cleanHeader(request.headers.get("x-request-id"), 64) ?? randomUUID().replaceAll("-", "");
  headers["x-request-id"] = requestId;
  if (!secret || secret.length < 32) return;

  const trustProxyIP = process.env.TRUST_PROXY_CLIENT_IP === "true";
  const forwarded = request.headers.get("x-forwarded-for")?.split(",", 1)[0]?.trim();
  const clientIP = trustProxyIP ? (cleanHeader(request.headers.get("x-real-ip"), 45) ?? cleanHeader(forwarded ?? null, 45) ?? "") : "";
  const userAgent = cleanHeader(request.headers.get("user-agent"), 512) ?? "";
  const deviceID = cleanHeader(request.headers.get("x-una-device-id"), 256) ?? cleanHeader(request.cookies.get("una_device_id")?.value ?? null, 256) ?? "";
  const timestamp = Math.floor(Date.now() / 1000).toString();
  const canonical = [timestamp, requestId, clientIP, userAgent, deviceID].join("\n");
  const signature = createHmac("sha256", secret).update(canonical).digest("hex");
  headers["x-una-metadata-timestamp"] = timestamp;
  headers["x-una-client-ip"] = clientIP;
  headers["x-una-client-user-agent"] = userAgent;
  headers["x-una-client-device-id"] = deviceID;
  headers["x-una-metadata-signature"] = signature;
}

function cleanHeader(value: string | null, max: number): string | null {
  if (!value || value.length > max || /[\r\n]/.test(value)) return null;
  return value.trim();
}

export function readTokens(payload: unknown): AuthTokens | null {
  if (!payload || typeof payload !== "object") return null;
  const value = payload as Partial<AuthTokens>;
  if (typeof value.access_token !== "string" || typeof value.refresh_token !== "string") return null;
  const expiresIn = typeof value.expires_in === "number" && value.expires_in > 0 ? value.expires_in : 900;
  return { access_token: value.access_token, refresh_token: value.refresh_token, expires_in: expiresIn };
}

export function readUser(payload: unknown): AuthUser | null {
  if (!payload || typeof payload !== "object") return null;
  const user = (payload as { user?: unknown }).user;
  if (!user || typeof user !== "object") return null;
  const value = user as Partial<AuthUser>;
  if (typeof value.id !== "string" || typeof value.email !== "string") return null;
  return {
    id: value.id,
    email: value.email,
    role: value.role ?? "user",
    status: value.status ?? "active",
    provisioning_status: value.provisioning_status ?? "token_pending",
    created_at: value.created_at ?? "",
    email_verified_at: typeof value.email_verified_at === "string" ? value.email_verified_at : undefined,
  };
}

export function safeReturnPath(value: string | null): string {
  if (!value || !value.startsWith("/") || value.includes("\\")) return "/console";
  try {
    const parsed = new URL(value, "http://una.local");
    if (parsed.origin !== "http://una.local") return "/console";
    return `${parsed.pathname}${parsed.search}`;
  } catch {
    return "/console";
  }
}

const cookieSecure = process.env.COOKIE_SECURE === undefined
  ? process.env.NODE_ENV === "production"
  : process.env.COOKIE_SECURE === "true";

export const accessCookie = {
  httpOnly: true,
  sameSite: "lax" as const,
  secure: cookieSecure,
  path: "/",
  maxAge: 900,
};

export const refreshCookie = {
  httpOnly: true,
  sameSite: "strict" as const,
  secure: cookieSecure,
  path: "/api/auth",
  maxAge: 30 * 86400,
};

export function clearAuthCookies(response: NextResponse) {
  response.cookies.set("una_access", "", { ...accessCookie, maxAge: 0 });
  response.cookies.set("una_refresh", "", { ...refreshCookie, maxAge: 0 });
}

export function isSameOriginRequest(request: NextRequest): boolean {
  const origin = request.headers.get("origin");
  if (!origin) return false;
  const configured = process.env.CONSOLE_ORIGIN?.trim();
  const expected = process.env.CONSOLE_ALLOWED_ORIGINS?.trim()
    ? process.env.CONSOLE_ALLOWED_ORIGINS.split(",").map((value) => value.trim())
    : [configured || request.nextUrl.origin];
  try {
    return expected.some((value) => new URL(origin).origin === new URL(value).origin);
  } catch {
    return false;
  }
}

// 统一的 no-store JSON 响应。替代各 route 手写的 noStore()——那些副本已经漂移
// （wallet 带 Pragma、referral/me 不带），安全头不一致。
export function consoleJSON(payload: unknown, status = 200, extraHeaders?: HeadersInit) {
  const response = NextResponse.json(payload, { status });
  response.headers.set("Cache-Control", "no-store, no-cache, must-revalidate");
  response.headers.set("Pragma", "no-cache");
  response.headers.set("Referrer-Policy", "no-referrer");
  response.headers.set("X-Content-Type-Options", "nosniff");
  response.headers.set("X-Frame-Options", "DENY");
  if (extraHeaders) {
    new Headers(extraHeaders).forEach((value, key) => response.headers.set(key, value));
  }
  return response;
}

export function validatedUpstreamJSON<T>(response: Response, payload: unknown, schema: ZodType<T>, message: string) {
  if (!response.ok) return consoleJSON(payload, response.status);
  const parsed = schema.safeParse(payload);
  if (!parsed.success) {
    return consoleJSON({ code: "INVALID_UPSTREAM_RESPONSE", message }, 502);
  }
  return consoleJSON(parsed.data, response.status);
}

export function upstreamUnavailable(message = "服务暂时不可用") {
  return consoleJSON({ code: "BUSINESS_API_UNAVAILABLE", message }, 503);
}

// 写操作统一入口：同源校验 + content-type + 体积上限 + JSON 解析 + 可选 Zod 契约。
export async function parseConsoleJSON<T = unknown>(
  request: NextRequest,
  schema?: ZodType<T>,
): Promise<{ data: T } | { response: NextResponse }> {
  if (!isSameOriginRequest(request)) {
    return { response: consoleJSON({ code: "INVALID_ORIGIN", message: "请求来源校验失败" }, 403) };
  }
  const contentType = request.headers.get("content-type")?.split(";", 1)[0]?.trim().toLowerCase();
  if (contentType !== "application/json") {
    return { response: consoleJSON({ code: "INVALID_CONTENT_TYPE", message: "仅接受 JSON 请求" }, 415) };
  }
  const declaredLength = Number(request.headers.get("content-length") || "0");
  if (Number.isFinite(declaredLength) && declaredLength > MAX_BODY_BYTES) {
    return { response: consoleJSON({ code: "REQUEST_TOO_LARGE", message: "请求内容过大" }, 413) };
  }
  let text: string;
  try {
    text = await request.text();
  } catch {
    return { response: consoleJSON({ code: "VALIDATION_ERROR", message: "请求格式不正确" }, 400) };
  }
  if (Buffer.byteLength(text, "utf8") > MAX_BODY_BYTES) {
    return { response: consoleJSON({ code: "REQUEST_TOO_LARGE", message: "请求内容过大" }, 413) };
  }
  try {
    const data = JSON.parse(text) as unknown;
    if (!schema) return { data: data as T };
    const parsed = schema.safeParse(data);
    if (!parsed.success) {
      return { response: consoleJSON({ code: "VALIDATION_ERROR", message: "请求字段不符合接口契约" }, 400) };
    }
    return { data: parsed.data };
  } catch {
    return { response: consoleJSON({ code: "VALIDATION_ERROR", message: "请求格式不正确" }, 400) };
  }
}
