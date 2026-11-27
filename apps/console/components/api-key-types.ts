export const KEY_STATUSES = ["pending", "active", "revocation_pending", "revoked"] as const;
export type KeyStatus = (typeof KEY_STATUSES)[number];

export const DELIVERY_STATUSES = ["not_ready", "ready", "consumed", "expired"] as const;
export type DeliveryStatus = (typeof DELIVERY_STATUSES)[number];

export const OPERATION_STATUSES = ["pending", "provisioning", "retry_wait", "failed", "active", "revocation_pending", "revoked"] as const;
export type OperationStatus = (typeof OPERATION_STATUSES)[number];

export type APIKeyItem = {
  id: string;
  name: string;
  key_prefix?: string;
  key_suffix?: string;
  status: KeyStatus;
  delivery_status: DeliveryStatus;
  delivery_expires_at?: string;
  delivery_consumed_at?: string;
  last_error_code?: string;
  last_used_at?: string;
  revoked_at?: string;
  created_at: string;
  updated_at: string;
};

export type UIState = "issuing" | "issue_failed" | "claimable" | "in_use" | "delivery_expired" | "revoking" | "revoked";

export function deriveUIState(item: APIKeyItem, operationStatus: OperationStatus | undefined, nowMs: number): UIState {
  if (item.status === "revoked") return "revoked";
  if (item.status === "revocation_pending") return "revoking";
  if (item.status === "pending") return operationStatus === "failed" ? "issue_failed" : "issuing";
  if (item.delivery_status === "consumed") return "in_use";
  if (item.delivery_status === "ready") {
    const expiresAt = item.delivery_expires_at ? Date.parse(item.delivery_expires_at) : Number.NaN;
    if (Number.isFinite(expiresAt) && expiresAt > nowMs) return "claimable";
  }
  return "delivery_expired";
}

export function needsPolling(state: UIState): boolean {
  return state === "issuing" || state === "revoking";
}

// 与 BFF 路由的 ID 校验保持一致：ID 会拼进 /api/keys/<id> 请求路径，
// 形状不对的 ID 在读入时就拒绝，而不是等轮询/领取请求打到路由才 400。
const KEY_ID_PATTERN = /^[a-f0-9]{32}$/;

export function isAPIKeyItem(value: unknown): value is APIKeyItem {
  if (!value || typeof value !== "object") return false;
  const item = value as Record<string, unknown>;
  return typeof item.id === "string"
    && KEY_ID_PATTERN.test(item.id)
    && typeof item.name === "string"
    && KEY_STATUSES.includes(item.status as KeyStatus)
    && DELIVERY_STATUSES.includes(item.delivery_status as DeliveryStatus)
    && typeof item.created_at === "string"
    && typeof item.updated_at === "string"
    && isOptionalString(item.key_prefix)
    && isOptionalString(item.key_suffix)
    && isOptionalString(item.delivery_expires_at)
    && isOptionalString(item.delivery_consumed_at)
    && isOptionalString(item.last_error_code)
    && isOptionalString(item.last_used_at)
    && isOptionalString(item.revoked_at);
}

export function isOperationStatus(value: unknown): value is OperationStatus {
  return OPERATION_STATUSES.includes(value as OperationStatus);
}

// 任一记录不合法即整包返回 null（fail-closed）：后端合同漂移时宁可让页面显式报错，
// 也不能静默过滤——否则仍然有效的 Key 会从列表消失，用户既发现不了也无法吊销。
export function readAPIKeys(payload: unknown): APIKeyItem[] | null {
  if (!payload || typeof payload !== "object") return null;
  const value = (payload as { api_keys?: unknown }).api_keys;
  if (!Array.isArray(value) || !value.every(isAPIKeyItem)) return null;
  return value;
}

function isOptionalString(value: unknown): boolean {
  return value === undefined || typeof value === "string";
}
