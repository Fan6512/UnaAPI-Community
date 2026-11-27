import type { NextRequest } from "next/server";
import { z } from "zod";
import { consoleJSON, forwardAuthorized, parseConsoleJSON, upstreamUnavailable, validatedUpstreamJSON } from "@/lib/auth-proxy";
import { ownerCodeSchema } from "@/lib/recharge-code";

export async function GET(request: NextRequest) { return owner(request, "GET"); }
export async function POST(request: NextRequest) { return owner(request, "POST"); }
async function owner(request: NextRequest, method: "GET" | "POST") {
  const token = request.cookies.get("una_access")?.value;
  if (!token) return consoleJSON({ code: "INVALID_TOKEN", message: "请先登录" }, 401);
  let body: unknown;
  if (method === "POST") {
    const parsed = await parseConsoleJSON(request, z.object({ action: z.enum(["create", "disable", "rotate"]) }).strict());
    if ("response" in parsed) return parsed.response;
    body = parsed.data;
  }
  try {
    const { response, payload } = await forwardAuthorized("/api/v1/recharge-code", method, token, body, request);
    return validatedUpstreamJSON(response, payload, ownerCodeSchema, "充值码返回格式异常");
  } catch { return upstreamUnavailable(); }
}
