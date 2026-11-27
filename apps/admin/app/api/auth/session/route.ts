import { NextRequest, NextResponse } from "next/server";
import { clearAdminCookies, forwardAdmin, setAdminTokens } from "@/lib/admin-proxy";
import { readPrincipal, readTokenPair } from "@/lib/admin-types";
import { adminPath, safeAdminReturnPath } from "@/lib/paths";

export async function GET(request: NextRequest) {
  const returnTo = safeAdminReturnPath(request.nextUrl.searchParams.get("return"));
  const accessToken = request.cookies.get("una_admin_access")?.value;
  if (accessToken) {
    try {
      const { response, payload } = await forwardAdmin("/api/v1/admin/auth/me", "GET", request, { accessToken });
      const principal = response.ok && payload && typeof payload === "object" ? readPrincipal((payload as { principal?: unknown }).principal) : null;
      if (principal) return redirectNoStore(returnTo);
    } catch {
      return serviceUnavailable();
    }
  }

  const refreshToken = request.cookies.get("una_admin_refresh")?.value;
  if (!refreshToken) return clearAndRedirect(adminPath("/login"));
  try {
    const { response, payload } = await forwardAdmin("/api/v1/admin/auth/refresh", "POST", request, { body: { refresh_token: refreshToken } });
    const tokens = response.ok ? readTokenPair(payload) : null;
    if (!tokens) return clearAndRedirect(adminPath("/login"));
    const result = redirectNoStore(returnTo);
    setAdminTokens(result, tokens);
    return result;
  } catch {
    return serviceUnavailable();
  }
}

function redirectNoStore(path: string) {
  return new NextResponse(null, {
    status: 307,
    headers: {
      location: path,
      "Cache-Control": "no-store",
      "X-Robots-Tag": "noindex, nofollow, noarchive",
    },
  });
}

function clearAndRedirect(path: string) {
  const result = redirectNoStore(path);
  clearAdminCookies(result);
  return result;
}

function serviceUnavailable() {
  return NextResponse.json({ code: "BUSINESS_API_UNAVAILABLE", message: "管理服务暂时不可用" }, {
    status: 503,
    headers: { "Cache-Control": "no-store", "X-Robots-Tag": "noindex, nofollow, noarchive" },
  });
}
