import { NextRequest } from "next/server";
import {
  adminJSON,
  clearAdminCookies,
  forwardAdmin,
  parseAdminJSON,
  upstreamUnavailable,
} from "@/lib/admin-proxy";
import { passwordChangeSchema } from "@/lib/governance-schemas";
export async function POST(request: NextRequest) {
  const token = request.cookies.get("una_admin_access")?.value;
  if (!token)
    return adminJSON(
      { code: "INVALID_ADMIN_SESSION", message: "管理会话已失效" },
      401,
    );
  const parsed = await parseAdminJSON(request, passwordChangeSchema);
  if ("response" in parsed) return parsed.response;
  try {
    const { response, payload } = await forwardAdmin(
      "/api/v1/admin/settings/password",
      "POST",
      request,
      { accessToken: token, body: parsed.data },
    );
    const result = adminJSON(payload, response.status);
    if (response.ok) clearAdminCookies(result);
    return result;
  } catch {
    return upstreamUnavailable();
  }
}
