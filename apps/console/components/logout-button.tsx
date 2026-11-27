"use client";

import { useRouter } from "next/navigation";
import { useState } from "react";

export function LogoutButton() {
  const router = useRouter();
  const [pending, setPending] = useState(false);
  async function logout() {
    setPending(true);
    await fetch("/api/auth/logout", { method: "POST" });
    router.replace("/login");
    router.refresh();
  }
  return <button className="profile-button" onClick={logout} disabled={pending} title="退出登录"><span>U</span><i>{pending ? "退出中" : "退出"}</i></button>;
}
