import { createHmac, randomUUID } from "node:crypto";
import type { NextRequest } from "next/server";
import { NextResponse } from "next/server";
import type { ZodType } from "zod";
import type { AdminTokenPair } from "@/lib/admin-types";

const MAX_BODY_BYTES = 16 * 1024;
const REQUEST_TIMEOUT_MS = 8_000;

const allowedAdminPaths = new Set([
  "/api/v1/admin/auth/login",
  "/api/v1/admin/auth/initial-password",
  "/api/v1/admin/auth/mfa/enroll",
  "/api/v1/admin/auth/mfa/confirm",
  "/api/v1/admin/auth/mfa/verify",
  "/api/v1/admin/auth/refresh",
  "/api/v1/admin/auth/logout",
  "/api/v1/admin/auth/step-up",
  "/api/v1/admin/auth/me",
  "/api/v1/admin/models",
  "/api/v1/admin/models/detail",
  "/api/v1/admin/models/serving",
  "/api/v1/admin/models/serving/retry",
  "/api/v1/admin/billing/ingest-status",
  "/api/v1/admin/models/revisions",
  "/api/v1/admin/channels",
  "/api/v1/admin/channels/batch",
  "/api/v1/admin/channels/batch/preview",
  "/api/v1/admin/channels/mappings/batch",
  "/api/v1/admin/channels/mappings/batch/preview",
  "/api/v1/admin/channels/detail",
  "/api/v1/admin/channels/credential",
  "/api/v1/admin/channels/adopt-legacy",
  "/api/v1/admin/channels/test",
  "/api/v1/admin/channels/models",
  "/api/v1/admin/channels/mappings",
  "/api/v1/admin/channels/mappings/detail",
  "/api/v1/admin/channels/mappings/confirm-image",
  "/api/v1/admin/requests",
  "/api/v1/admin/requests/detail",
  "/api/v1/admin/operations",
  "/api/v1/admin/users",
  "/api/v1/admin/users/detail",
  "/api/v1/admin/users/security-events",
  "/api/v1/admin/users/keys",
  "/api/v1/admin/users/keys/revoke",
  "/api/v1/admin/users/wallet",
  "/api/v1/admin/users/wallet/transactions",
  "/api/v1/admin/users/wallet/adjust",
  "/api/v1/admin/users/status",
  "/api/v1/admin/users/role",
  "/api/v1/admin/users/logout",
  "/api/v1/admin/risk/events",
  "/api/v1/admin/risk/events/action",
  "/api/v1/admin/tasks",
  "/api/v1/admin/tasks/retry",
  "/api/v1/admin/audit",
  "/api/v1/admin/settings/admins",
  "/api/v1/admin/settings/password",
  "/api/v1/admin/settings/recovery-codes/rotate",
  "/api/v1/admin/settings/mfa/reset",
  "/api/v1/admin/agents",
  "/api/v1/admin/withdrawals",
]);

export const businessApiUrl = process.env.BUSINESS_API_URL?.trim() || "http://127.0.0.1:8081";

function isAllowedAdminPath(path: string) {
  if (!path.startsWith("/")) return false;
  try {
    const parsed = new URL(path, "http://una-admin.internal");
    return parsed.origin === "http://una-admin.internal" && allowedAdminPaths.has(parsed.pathname);
  } catch {
    return false;
  }
}

function cookieSecure() {
  if (process.env.ADMIN_COOKIE_SECURE === "true") return true;
  if (process.env.ADMIN_COOKIE_SECURE === "false") return false;
  return process.env.NODE_ENV === "production";
}

const cookieBase = {
  httpOnly: true,
  secure: cookieSecure(),
  sameSite: "strict" as const,
  path: "/admin",
  priority: "high" as const,
};

export const accessCookie = cookieBase;
export const refreshCookie = { ...cookieBase, maxAge: 12 * 60 * 60 };
export const challengeCookie = { ...cookieBase, maxAge: 5 * 60 };

export type AdminProxyResult = { response: Response; payload: unknown };

export async function forwardAdmin(
  path: string,
  method: "GET" | "POST" | "PATCH" | "PUT",
  request?: NextRequest,
  options: { body?: unknown; accessToken?: string; idempotencyKey?: string } = {},
): Promise<AdminProxyResult> {
  if (!isAllowedAdminPath(path)) throw new Error("admin BFF path is not allowlisted");
  const headers: Record<string, string> = { "x-client": "una-admin" };
  if (options.body !== undefined) headers["content-type"] = "application/json";
  if (options.accessToken) headers.authorization = `Bearer ${options.accessToken}`;
  if (options.idempotencyKey) headers["x-idempotency-key"] = options.idempotencyKey;
  addSignedClientMetadata(headers, request);

  const response = await fetch(`${businessApiUrl}${path}`, {
    method,
    headers,
    body: options.body === undefined ? undefined : JSON.stringify(options.body),
    cache: "no-store",
    signal: AbortSignal.timeout(REQUEST_TIMEOUT_MS),
  });
  const payload = await readPayload(response);
  return { response, payload: response.ok ? payload : sanitizeError(payload) };
}

export function isSameOriginRequest(request: NextRequest) {
  const origin = request.headers.get("origin");
  if (!origin) return false;
  const expected = process.env.ADMIN_ORIGIN?.trim() || request.nextUrl.origin;
  try {
    return new URL(origin).origin === new URL(expected).origin;
  } catch {
    return false;
  }
}

export async function parseAdminJSON<T>(request: NextRequest, schema: ZodType<T>, maxBodyBytes = MAX_BODY_BYTES): Promise<{ data: T } | { response: NextResponse }> {
  if (!isSameOriginRequest(request)) {
    return { response: adminJSON({ code: "INVALID_ORIGIN", message: "请求来源校验失败" }, 403) };
  }
  const contentType = request.headers.get("content-type")?.split(";", 1)[0]?.trim().toLowerCase();
  if (contentType !== "application/json") {
    return { response: adminJSON({ code: "INVALID_CONTENT_TYPE", message: "仅接受 JSON 请求" }, 415) };
  }
  const declaredLength = Number(request.headers.get("content-length") || "0");
  if (Number.isFinite(declaredLength) && declaredLength > maxBodyBytes) {
    return { response: adminJSON({ code: "REQUEST_TOO_LARGE", message: "请求内容过大" }, 413) };
  }
  let text: string;
  try {
    text = await request.text();
  } catch {
    return { response: adminJSON({ code: "VALIDATION_ERROR", message: "请求格式不正确" }, 400) };
  }
  if (Buffer.byteLength(text, "utf8") > maxBodyBytes) {
    return { response: adminJSON({ code: "REQUEST_TOO_LARGE", message: "请求内容过大" }, 413) };
  }
  let value: unknown;
  try {
    value = JSON.parse(text);
  } catch {
    return { response: adminJSON({ code: "VALIDATION_ERROR", message: "请求格式不正确" }, 400) };
  }
  const parsed = schema.safeParse(value);
  if (!parsed.success) {
    return { response: adminJSON({ code: "VALIDATION_ERROR", message: "请检查输入内容" }, 400) };
  }
  return { data: parsed.data };
}

export function requestIdempotencyKey(request: NextRequest) {
  const provided = cleanHeader(request.headers.get("x-idempotency-key"), 96);
  if (provided && /^[A-Za-z0-9][A-Za-z0-9._:-]{15,95}$/.test(provided)) return provided;
  return randomUUID();
}

export function setAdminTokens(response: NextResponse, tokens: AdminTokenPair) {
  response.cookies.set("una_admin_access", tokens.access_token, { ...accessCookie, maxAge: tokens.expires_in });
  response.cookies.set("una_admin_refresh", tokens.refresh_token, refreshCookie);
}

export function setAdminChallenge(response: NextResponse, token: string, expiresIn: number) {
  response.cookies.set("una_admin_challenge", token, { ...challengeCookie, maxAge: Math.min(Math.max(expiresIn, 1), 600) });
}

export function clearAdminChallenge(response: NextResponse) {
  response.cookies.set("una_admin_challenge", "", { ...challengeCookie, maxAge: 0 });
}

export function clearAdminCookies(response: NextResponse) {
  response.cookies.set("una_admin_access", "", { ...accessCookie, maxAge: 0 });
  response.cookies.set("una_admin_refresh", "", { ...refreshCookie, maxAge: 0 });
  clearAdminChallenge(response);
}

export function adminJSON(payload: unknown, status = 200) {
  const response = NextResponse.json(payload, { status });
  response.headers.set("Cache-Control", "no-store, no-cache, must-revalidate");
  response.headers.set("Pragma", "no-cache");
  response.headers.set("Referrer-Policy", "no-referrer");
  response.headers.set("X-Content-Type-Options", "nosniff");
  response.headers.set("X-Frame-Options", "DENY");
  response.headers.set("X-Robots-Tag", "noindex, nofollow, noarchive");
  return response;
}

// A narrow, non-secret diagnostic for Admin -> Business API transport failures.
// Never include the upstream URL, error.message, request body or credentials.
function classifyUpstreamFailure(error: unknown): "timeout" | "connection" | "unknown" {
  if (!(error instanceof Error)) return "unknown";
  if (error.name === "TimeoutError" || error.name === "AbortError") return "timeout";
  const cause = (error as Error & { cause?: { code?: unknown } }).cause;
  if (cause?.code === "ETIMEDOUT") return "timeout";
  if (["ECONNREFUSED", "ENOTFOUND", "EAI_AGAIN", "ECONNRESET", "EHOSTUNREACH"].includes(String(cause?.code))) return "connection";
  return "unknown";
}

export function upstreamUnavailable(error?: unknown, route?: "channels/batch/preview") {
  if (error === undefined) {
    return adminJSON({ code: "BUSINESS_API_UNAVAILABLE", message: "管理服务暂时不可用" }, 503);
  }
  const category = classifyUpstreamFailure(error);
  const requestId = randomUUID().replaceAll("-", "");
  // The route name is a fixed internal literal, not user input.
  console.error("ADMIN_BUSINESS_UPSTREAM_FAILURE", { route: route ?? "unknown", category, request_id: requestId });
  const response = adminJSON({
    code: "BUSINESS_API_UNAVAILABLE",
    message: "管理服务暂时不可用",
    diagnostic: category,
  }, 503);
  response.headers.set("x-request-id", requestId);
  return response;
}

function addSignedClientMetadata(headers: Record<string, string>, request?: NextRequest) {
  if (!request) return;
  const requestId = cleanHeader(request.headers.get("x-request-id"), 64) || randomUUID().replaceAll("-", "");
  headers["x-request-id"] = requestId;
  const secret = process.env.ADMIN_BFF_METADATA_SECRET?.trim();
  if (!secret || secret.length < 32) return;

  const trustProxyIP = process.env.TRUST_PROXY_CLIENT_IP === "true";
  const forwarded = request.headers.get("x-forwarded-for")?.split(",", 1)[0]?.trim() || null;
  const clientIP = trustProxyIP ? cleanHeader(request.headers.get("x-real-ip"), 45) || cleanHeader(forwarded, 45) || "" : "";
  const userAgent = cleanHeader(request.headers.get("user-agent"), 512) || "";
  const timestamp = Math.floor(Date.now() / 1000).toString();
  const canonical = [timestamp, requestId, clientIP, userAgent, ""].join("\n");
  headers["x-una-metadata-timestamp"] = timestamp;
  headers["x-una-client-ip"] = clientIP;
  headers["x-una-client-user-agent"] = userAgent;
  headers["x-una-client-device-id"] = "";
  headers["x-una-metadata-signature"] = createHmac("sha256", secret).update(canonical).digest("hex");
}

function cleanHeader(value: string | null, max: number) {
  if (!value || value.length > max || /[\r\n]/.test(value)) return null;
  const trimmed = value.trim();
  return trimmed || null;
}

async function readPayload(response: Response) {
  return response.json().catch(() => ({ code: "INVALID_UPSTREAM_RESPONSE", message: "管理服务返回了无效响应" }));
}

function sanitizeError(payload: unknown) {
  if (!payload || typeof payload !== "object") return { code: "UPSTREAM_ERROR", message: "管理请求失败" };
  const value = payload as { code?: unknown; message?: unknown };
  return {
    code: typeof value.code === "string" ? value.code.slice(0, 80) : "UPSTREAM_ERROR",
    message: typeof value.message === "string" ? value.message.slice(0, 240) : "管理请求失败",
  };
}
