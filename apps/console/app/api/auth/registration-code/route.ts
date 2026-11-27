import { NextRequest } from "next/server";
import { consoleJSON, forwardAuth, parseConsoleJSON, upstreamUnavailable } from "@/lib/auth-proxy";
import { registrationCodeSchema } from "@/lib/schemas";

export async function POST(request: NextRequest) {
  try {
    const parsed = await parseConsoleJSON(request, registrationCodeSchema); if ("response" in parsed) return parsed.response;
    const body = parsed.data;
    const { response, payload } = await forwardAuth("/api/v1/auth/registration-code", body, request);
    return consoleJSON(payload, response.status);
  } catch {
    return upstreamUnavailable("认证服务暂时不可用");
  }
}
