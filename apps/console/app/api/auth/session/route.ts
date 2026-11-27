import { NextRequest, NextResponse } from "next/server";
import {
  accessCookie,
  clearAuthCookies,
  forwardAuth,
  forwardMe,
  readTokens,
  refreshCookie,
  safeReturnPath,
} from "@/lib/auth-proxy";

export async function GET(request: NextRequest) {
  const returnTo = safeReturnPath(request.nextUrl.searchParams.get("return"));
  const accessToken = request.cookies.get("una_access")?.value;

  if (accessToken) {
    try {
      const { response } = await forwardMe(accessToken);
      if (response.ok) return relativeRedirect(returnTo);
    } catch {
      return NextResponse.json({ message: "认证服务暂时不可用" }, { status: 503 });
    }
  }

  const refreshToken = request.cookies.get("una_refresh")?.value;
  if (!refreshToken) return clearAndRedirect("/login");

  try {
    const { response, payload } = await forwardAuth("/api/v1/auth/refresh", {
      refresh_token: refreshToken,
    }, request);
    const tokens = response.ok ? readTokens(payload) : null;
    if (!tokens) return clearAndRedirect("/login");

    const result = relativeRedirect(returnTo);
    result.cookies.set("una_access", tokens.access_token, {
      ...accessCookie,
      maxAge: tokens.expires_in,
    });
    result.cookies.set("una_refresh", tokens.refresh_token, refreshCookie);
    return result;
  } catch {
    return NextResponse.json({ message: "认证服务暂时不可用" }, { status: 503 });
  }
}

function relativeRedirect(path: string) {
  return new NextResponse(null, { status: 307, headers: { location: path } });
}

function clearAndRedirect(path: string) {
  const result = relativeRedirect(path);
  clearAuthCookies(result);
  return result;
}