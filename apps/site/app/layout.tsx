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
  title: "UnaAPI｜国内 AI 模型统一接入平台",
  description: "连接国内主流 AI 模型，统一鉴权、模型别名、调用追踪与账单管理。",
  applicationName: "UnaAPI",
  icons: { icon: "/icon.png" },
};

export const viewport: Viewport = {
  colorScheme: "light dark",
  themeColor: [
    { media: "(prefers-color-scheme: light)", color: "#eeefe9" },
    { media: "(prefers-color-scheme: dark)", color: "#071018" },
  ],
};

const themeScript = `
  (() => {
    try {
      const saved = localStorage.getItem("una-theme");
      const theme = saved === "light" || saved === "dark" ? saved : "light";
      document.documentElement.dataset.theme = theme;
      document.documentElement.style.colorScheme = theme;
    } catch (_) {
      document.documentElement.dataset.theme = "light";
    }
  })();
`;

export default function RootLayout({ children }: Readonly<{ children: React.ReactNode }>) {
  return (
    <html lang="zh-CN" data-theme="light" suppressHydrationWarning>
      <head>
        <script dangerouslySetInnerHTML={{ __html: themeScript }} />
        <noscript><style>{`.hero-title span{filter:none!important;opacity:1!important;transform:none!important}`}</style></noscript>
      </head>
      <body className={`${inter.variable} ${jetbrainsMono.variable}`}>{children}</body>
    </html>
  );
}
