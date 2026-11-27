import { NextRequest } from "next/server";
import { adminJSON, clearAdminCookies, forwardAdmin, parseAdminJSON, requestIdempotencyKey } from "@/lib/admin-proxy";
import { emptySchema } from "@/lib/schemas";

export async function POST(request: NextRequest) {
  const parsed = await parseAdminJSON(request, emptySchema);
  if ("response" in parsed) return parsed.response;
  const refreshToken = request.cookies.get("una_admin_refresh")?.value;
  if (refreshToken) {
    try {
      await forwardAdmin("/api/v1/admin/auth/logout", "POST", request, {
        body: { refresh_token: refreshToken },
        idempotencyKey: requestIdempotencyKey(request),
      });
    } catch {
      // 远端不可用时仍清理本地管理员 Cookie，避免浏览器继续持有会话。
    }
  }
  const result = adminJSON({ ok: true });
  clearAdminCookies(result);
  return result;
}
