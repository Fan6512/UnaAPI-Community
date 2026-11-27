import Image from "next/image";
import Link from "next/link";

export function AdminBrand({ compact = false }: { compact?: boolean }) {
  return (
    <Link className={`admin-brand ${compact ? "admin-brand--compact" : ""}`} href="/dashboard" aria-label="前往 UnaAPI 管理总览">
      <Image src="/admin/unaapi-logo-brand-white.png" width={144} height={32} alt="UnaAPI" priority />
      {!compact && <span>ADMIN CONTROL</span>}
    </Link>
  );
}
