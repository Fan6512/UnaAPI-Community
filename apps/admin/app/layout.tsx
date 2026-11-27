import type { Metadata, Viewport } from "next";
import localFont from "next/font/local";
import "./globals.css";

// 自托管字体（OFL 1.1，来源与哈希见 .ai/evidence/2026-08-29-selfhosted-fonts-provenance.md）
const inter = localFont({
  src: "./fonts/inter-var-latin.woff2",
  variable: "--font-inter",
  display: "swap",
  weight: "100 900",
});

const jetbrainsMono = localFont({
  src: "./fonts/jetbrains-mono-var-latin.woff2",
  variable: "--font-jetbrains-mono",
  display: "swap",
  weight: "100 800",
});

export const metadata: Metadata = {
  title: { default: "UnaAPI 管理中心", template: "%s | UnaAPI 管理中心" },
  description: "UnaAPI 独立运营与安全管理中心",
  robots: { index: false, follow: false, nocache: true },
};

export const viewport: Viewport = {
  colorScheme: "light",
  themeColor: "#eeefe9",
};

export default function RootLayout({ children }: Readonly<{ children: React.ReactNode }>) {
  return (
    <html lang="zh-CN">
      <body className={`${inter.variable} ${jetbrainsMono.variable}`}>{children}</body>
    </html>
  );
}
