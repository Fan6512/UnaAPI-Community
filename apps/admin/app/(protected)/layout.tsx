import type { ReactNode } from "react";
import { AdminShell } from "@/components/admin-shell";
import { requireAdminPrincipal } from "@/lib/session";

export default async function ProtectedLayout({ children }: { children: ReactNode }) {
  const principal = await requireAdminPrincipal();
  return <AdminShell principal={principal}>{children}</AdminShell>;
}
