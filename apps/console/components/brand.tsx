import Image from "next/image";
import Link from "next/link";

export function Brand({ compact = false }: { compact?: boolean }) {
  return (
    <Link className={`brand ${compact ? "brand--compact" : ""}`} href="/" aria-label="返回 UnaAPI 首页">
      {/* 横向品牌图按原始比例渲染，避免方形尺寸挤压 Logo。 */}
      <Image src="/unaapi-logo.png" width={98} height={28} alt="UnaAPI" priority />
      {!compact && (
        <span>
          <small>CONTROL PLANE</small>
        </span>
      )}
    </Link>
  );
}
