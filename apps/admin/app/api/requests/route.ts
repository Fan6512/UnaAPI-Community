import { NextRequest } from "next/server";
import {
  adminJSON,
  forwardAdmin,
  upstreamUnavailable,
} from "@/lib/admin-proxy";

const keys = [
  "user_id",
  "api_key_id",
  "model",
  "channel",
  "request_id",
  "type",
  "status",
  "from",
  "to",
  "cursor",
  "limit",
];
export async function GET(request: NextRequest) {
  const accessToken = request.cookies.get("una_admin_access")?.value;
  if (!accessToken)
    return adminJSON(
      { code: "INVALID_ADMIN_SESSION", message: "管理会话已失效" },
      401,
    );
  const query = new URLSearchParams();
  for (const key of keys) {
    const value = request.nextUrl.searchParams.get(key)?.trim();
    if (value) query.set(key, value.slice(0, 160));
  }
  try {
    const { response, payload } = await forwardAdmin(
      `/api/v1/admin/requests?${query}`,
      "GET",
      request,
      { accessToken },
    );
    return adminJSON(payload, response.status);
  } catch {
    return upstreamUnavailable();
  }
}
