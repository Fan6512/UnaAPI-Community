import { NextRequest } from "next/server";
import { z } from "zod";
import { consoleJSON, forwardAuthorized, parseConsoleJSON, upstreamUnavailable } from "@/lib/auth-proxy";

const createOrderSchema = z.object({
  payment_method: z.enum(["alipay", "wechat", "scan"]).optional(),
  amount: z.number().int().min(100).max(9_999_999_999),
}).strict();

export async function POST(request: NextRequest) {
  const accessToken = request.cookies.get("una_access")?.value;
  if (!accessToken) return consoleJSON({ code: "INVALID_TOKEN", message: "登录已过期" }, 401);

  const parsed = await parseConsoleJSON(request, createOrderSchema);
  if ("response" in parsed) return parsed.response;

  try {
    const { response, payload } = await forwardAuthorized(
      "/api/v1/payments/orders",
      "POST",
      accessToken,
      parsed.data,
      request
    );
    return consoleJSON(payload, response.status);
  } catch {
    return upstreamUnavailable("支付服务暂时不可用");
  }
}

export async function GET(request: NextRequest) {
  const accessToken = request.cookies.get("una_access")?.value;
  if (!accessToken) return consoleJSON({ code: "INVALID_TOKEN", message: "登录已过期" }, 401);

  const { searchParams } = new URL(request.url);
  const page = searchParams.get("page") || "1";
  const pageSize = searchParams.get("page_size") || "20";

  try {
    const query = new URLSearchParams({ page, page_size: pageSize });
    const { response, payload } = await forwardAuthorized(
      `/api/v1/payments/orders?${query}`,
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
