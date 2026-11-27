import "server-only";
import { cookies } from "next/headers";
import { redirect } from "next/navigation";

export async function requireAdminChallenge() {
  const store = await cookies();
  // next/navigation 会处理 basePath，避免生成 /admin/admin/login。
  if (!store.get("una_admin_challenge")?.value) redirect("/login");
}
