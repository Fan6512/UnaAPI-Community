import { NextRequest } from "next/server";
import { consoleJSON, forwardAuthorized, isSameOriginRequest, upstreamUnavailable } from "@/lib/auth-proxy";

const SECRET_KEY_PATTERN = /^sk-una-[A-Za-z0-9]{16,96}$/;

export async function POST(request: NextRequest, context: { params: Promise<{ id: string }> }) {
  // consume 是 CAS 一次性领取：被第三方页面携带 cookie 伪造触发一次，用户唯一的
  // 领取机会就永久烧掉，因此同源校验必须在一切转发之前。
  // 这里不用 parseConsoleJSON——本请求无请求体，客户端也不发 content-type。
  if (!isSameOriginRequest(request)) {
    return consoleJSON({ code: "INVALID_ORIGIN", message: "请求来源校验失败" }, 403);
  }
  const accessToken = request.cookies.get("una_access")?.value;
  if (!accessToken) return consoleJSON({ code: "INVALID_TOKEN", message: "登录已过期" }, 401);
  const { id } = await context.params;
  if (!/^[a-f0-9]{32}$/.test(id)) return consoleJSON({ code: "VALIDATION_ERROR", message: "密钥标识不正确" }, 400);
  try {
    const { response, payload } = await forwardAuthorized(`/api/v1/api-keys/${id}/secret/consume`, "POST", accessToken, undefined, request);
    if (response.status === 200) {
      const key = payload && typeof payload === "object" ? (payload as { key?: unknown }).key : undefined;
      if (typeof key !== "string" || !SECRET_KEY_PATTERN.test(key)) {
        return consoleJSON({ code: "INVALID_UPSTREAM_RESPONSE", message: "密钥服务返回了无效响应" }, 502);
      }
      // 只回显校验过的 key 本身，绝不整体透传上游 payload。
      return consoleJSON({ key }, 200);
    }
    // 非 200 的 payload 已由 forwardAuthorized 统一脱敏（只留 code/message 并截断），
    // 这里不再叠加一层本地 sanitizeError。
    return consoleJSON(payload, response.status);
  } catch {
    return upstreamUnavailable("密钥服务暂时不可用");
  }
}
