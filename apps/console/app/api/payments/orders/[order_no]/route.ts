import { NextRequest } from "next/server";
import { consoleJSON, forwardAuthorized, paymentOrderNoPattern, upstreamUnavailable } from "@/lib/auth-proxy";

export async function GET(request: NextRequest, context: { params: Promise<{ order_no: string }> }) {
  const accessToken = request.cookies.get("una_access")?.value;
  if (!accessToken) return consoleJSON({ code: "INVALID_TOKEN", message: "登录已过期" }, 401);

  const { order_no } = await context.params;
  if (!paymentOrderNoPattern.test(order_no)) {
    return consoleJSON({ code: "VALIDATION_ERROR", message: "订单号格式不正确" }, 400);
  }

  try {
    const { response, payload } = await forwardAuthorized(
      `/api/v1/payments/orders/${order_no}`,
      "GET",
      accessToken,
      undefined,
      request
    );
    return consoleJSON(payload, response.status);
  } catch {
    return upstreamUnavailable("支付服务暂时不可用");
  }
}
