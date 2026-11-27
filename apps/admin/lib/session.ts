import "server-only";
import { cookies, headers } from "next/headers";
import { redirect } from "next/navigation";
import { forwardAdmin } from "@/lib/admin-proxy";
import { readPrincipal, type AdminPrincipal, type AdminRole } from "@/lib/admin-types";
import { isRoleAllowed } from "@/lib/permissions";
import { safeAdminReturnPath } from "@/lib/paths";

export async function requireAdminPrincipal(minimumRole: AdminRole = "viewer"): Promise<AdminPrincipal> {
  const store = await cookies();
  const accessToken = store.get("una_admin_access")?.value;
  const requestHeaders = await headers();
  const returnTo = safeAdminReturnPath(requestHeaders.get("x-admin-path"));
  if (!accessToken) redirect(`/api/auth/session?return=${encodeURIComponent(returnTo)}`);

  let result;
  try {
    result = await forwardAdmin("/api/v1/admin/auth/me", "GET", undefined, { accessToken });
  } catch {
    redirect("/service-unavailable");
  }
  const { response, payload } = result;
  const principal = response.ok && payload && typeof payload === "object"
    ? readPrincipal((payload as { principal?: unknown }).principal)
    : null;
  if (!principal) redirect(`/api/auth/session?return=${encodeURIComponent(returnTo)}`);
  if (!isRoleAllowed(principal.role, minimumRole)) redirect("/dashboard");
  return principal;
}
