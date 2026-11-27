import { cookies } from "next/headers";
import { redirect } from "next/navigation";
import { APIKeyManager } from "@/components/api-key-manager";
import { readAPIKeys, type APIKeyItem } from "@/components/api-key-types";
import { DashboardShell } from "@/components/dashboard-shell";
import { forwardAuthorized } from "@/lib/auth-proxy";

export default async function APIKeysPage() {
  const store = await cookies();
  const accessToken = store.get("una_access")?.value;
  if (!accessToken) redirect("/api/auth/session?return=/console/keys");

  let initialKeys: APIKeyItem[] = [];
  let initialError = "";
  try {
    const { response, payload } = await forwardAuthorized("/api/v1/api-keys", "GET", accessToken);
    if (response.status === 401 || response.status === 403) {
      redirect("/api/auth/session?return=/console/keys");
    }
    if (!response.ok) {
      initialError = messageOf(payload, "密钥服务暂时不可用，请稍后重试");
    } else {
      const keys = readAPIKeys(payload);
      if (keys === null) {
        initialError = "密钥服务返回了无效响应，请稍后重试";
      } else {
        initialKeys = keys;
      }
    }
  } catch (error) {
    if (error && typeof error === "object" && "digest" in error) throw error;
    initialError = "密钥服务暂时不可用，请稍后重试";
  }

  return (
    <DashboardShell active="keys">
      <div className="dashboard__content keys-content">
        <APIKeyManager initialKeys={initialKeys} initialError={initialError} />
      </div>
    </DashboardShell>
  );
}

function messageOf(payload: unknown, fallback: string): string {
  if (!payload || typeof payload !== "object") return fallback;
  const message = (payload as { message?: unknown }).message;
  return typeof message === "string" && message.length <= 200 ? message : fallback;
}
