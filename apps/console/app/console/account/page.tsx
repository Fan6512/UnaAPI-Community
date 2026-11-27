import { cookies } from "next/headers";
import { redirect } from "next/navigation";
import { AccountSettings } from "@/components/account-settings";
import { DashboardShell } from "@/components/dashboard-shell";
import { forwardMe, readUser } from "@/lib/auth-proxy";

export default async function AccountPage() {
  const store = await cookies();
  const accessToken = store.get("una_access")?.value;
  if (!accessToken) redirect("/api/auth/session?return=/console/account");
  try {
    const { response, payload } = await forwardMe(accessToken);
    if (response.status === 401 || response.status === 403) redirect("/api/auth/session?return=/console/account");
    if (!response.ok) throw new Error("account service unavailable");
    const user = readUser(payload);
    if (!user) redirect("/api/auth/session?return=/console/account");
    return <DashboardShell active="account"><div className="dashboard__content account-content"><AccountSettings user={user} /></div></DashboardShell>;
  } catch (error) {
    if (error && typeof error === "object" && "digest" in error) throw error;
    throw new Error("账户服务暂时不可用，请稍后重试。");
  }
}
