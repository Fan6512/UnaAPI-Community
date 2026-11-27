import { NextRequest } from "next/server";
import {
  clearAuthCookies,
  consoleJSON,
  forwardAuthorized,
  parseConsoleJSON,
  upstreamUnavailable,
} from "@/lib/auth-proxy";
import { changePasswordSchema } from "@/lib/schemas";

export async function PATCH(request: NextRequest) {
  const parsed = await parseConsoleJSON(request, changePasswordSchema);
  if ("response" in parsed) return parsed.response;

  const accessToken = request.cookies.get("una_access")?.value;
  if (!accessToken) return consoleJSON({ code: "INVALID_TOKEN", message: "登录已过期" }, 401);

  const input = parsed.data;

  try {
    const { response, payload } = await forwardAuthorized(
      "/api/v1/auth/password",
      "PATCH",
      accessToken,
      { current_password: input.current_password, new_password: input.new_password },
      request,
    );
    const result = consoleJSON(payload, response.status);
    if (response.ok) clearAuthCookies(result);
    return result;
  } catch {
    return upstreamUnavailable("账户安全服务暂时不可用");
  }
}
