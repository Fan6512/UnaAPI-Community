import type { NextRequest } from "next/server";
import { consoleJSON, forwardAuthorized, upstreamUnavailable, validatedUpstreamJSON } from "@/lib/auth-proxy";
import { codeRecordsSchema } from "@/lib/recharge-code";

export async function GET(request: NextRequest) {
  const token = request.cookies.get("una_access")?.value;
  if (!token) return consoleJSON({ code: "INVALID_TOKEN", message: "请先登录" }, 401);
  try {
    const { response, payload } = await forwardAuthorized("/api/v1/recharge-code/records", "GET", token, undefined, request);
    return validatedUpstreamJSON(response, payload, codeRecordsSchema, "到账记录返回格式异常");
  } catch { return upstreamUnavailable(); }
}
