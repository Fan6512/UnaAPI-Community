import type { NextRequest } from "next/server";
import { consoleJSON, forwardPublicRecharge, parseConsoleJSON, upstreamUnavailable } from "@/lib/auth-proxy";
import { publicRechargeInputs, publicRechargeOutputs } from "@/lib/recharge-code";

export async function POST(request: NextRequest, context: { params: Promise<{ operation: string }> }) {
  const { operation } = await context.params;
  if (operation !== "resolve" && operation !== "orders" && operation !== "status") return consoleJSON({ code: "NOT_FOUND", message: "接口不存在" }, 404);
  const parsed = await parseConsoleJSON(request);
  if ("response" in parsed) return parsed.response;
  const input = publicRechargeInputs[operation].safeParse(parsed.data);
  if (!input.success) return consoleJSON({ code: "VALIDATION_ERROR", message: "充值码或支付参数不正确" }, 400);
  try {
    const { response, payload } = await forwardPublicRecharge(operation, input.data, request);
    if (!response.ok) return consoleJSON(payload, response.status);
    const output = publicRechargeOutputs[operation].safeParse(payload);
    return output.success ? consoleJSON(output.data, response.status) : consoleJSON({ code: "INVALID_UPSTREAM_RESPONSE", message: "支付服务返回格式异常" }, 502);
  } catch { return upstreamUnavailable("支付服务暂不可用"); }
}
