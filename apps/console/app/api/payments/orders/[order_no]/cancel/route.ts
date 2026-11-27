import { NextRequest } from "next/server";
import { consoleJSON, forwardAuthorized, isSameOriginRequest, paymentOrderNoPattern, upstreamUnavailable } from "@/lib/auth-proxy";

export async function POST(request: NextRequest, context: { params: Promise<{ order_no: string }> }) {
  if (!isSameOriginRequest(request)) {
    return consoleJSON({ code: "INVALID_ORIGIN", message: "请求来源校验失败" }, 403);
  }

  const accessToken = request.cookies.get("una_access")?.value;
  if (!accessToken) return consoleJSON({ code: "INVALID_TOKEN", message: "登录已过期" }, 401);

  const { order_no } = await context.params;
  if (!paymentOrderNoPattern.test(order_no)) {
    return consoleJSON({ code: "VALIDATION_ERROR", message: "订单号格式不正确" }, 400);
  }

  try {
    const { response, payload } = await forwardAuthorized(
      `/api/v1/payments/orders/${order_no}/cancel`,
      "POST",
      accessToken,
      undefined,
      request
    );
    return consoleJSON(payload, response.status);
  } catch {
    return upstreamUnavailable("支付服务暂时不可用");
  }
}
