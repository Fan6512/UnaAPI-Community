import { NextRequest } from "next/server";
import { consoleJSON, forwardAuthorized, upstreamUnavailable, validatedUpstreamJSON } from "@/lib/auth-proxy";
import { modelStatusResponseSchema } from "@/lib/schemas";
export async function GET(request:NextRequest) {
 const token=request.cookies.get("una_access")?.value;
 if(!token) return consoleJSON({code:"INVALID_TOKEN",message:"登录已过期"},401);
 if(request.nextUrl.search) return consoleJSON({code:"VALIDATION_ERROR",message:"状态查询不接受额外参数"},400);
 try {
  const {response,payload}=await forwardAuthorized("/api/v1/model-status","GET",token,undefined,request);
  return validatedUpstreamJSON(response,payload,modelStatusResponseSchema,"模型状态返回格式异常");
 } catch { return upstreamUnavailable("模型状态暂时不可用"); }
}
