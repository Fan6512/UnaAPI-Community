export function adminErrorMessage(response: Pick<Response, "status" | "headers">, payload: { message?: string } | null, fallback: string) {
  // An HTML 503 without a JSON message is a different failure surface from
  // the Admin BFF's own structured BUSINESS_API_UNAVAILABLE response.
  // Do not claim which proxy generated it before inspecting the live route.
  const html503 = response.status === 503 && !payload?.message &&
    (response.headers.get("content-type") || "").toLowerCase().includes("text/html");
  const message = html503
    ? "接口返回 HTML 503，可能被网站代理或维护规则拦截；请检查响应来源，不必反复登录或提交 Key"
    : payload?.message || ({
      401: "管理会话已失效，请重新登录",
      403: "权限或安全验证未通过，请检查权限和二次认证",
      503: "管理服务暂不可用，可能处于维护状态；重新认证不能解除维护限制",
    } as Record<number, string>)[response.status] || fallback;
  const requestID = response.headers.get("x-request-id");
  return requestID ? `${message}（请求标识：${requestID}）` : message;
}
