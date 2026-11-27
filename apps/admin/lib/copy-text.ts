/** 在 HTTPS/localhost 优先使用 Clipboard API，HTTP 预览环境回退到同步复制命令。 */
export async function copyText(value: string): Promise<void> {
  if (!value) throw new Error("没有可复制的内容");

  if (typeof window !== "undefined" && window.isSecureContext && navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(value);
      return;
    } catch {
      // 浏览器可能因 HTTP、权限策略或用户设置拒绝，继续使用兼容回退。
    }
  }

  if (typeof document === "undefined" || !document.body) throw new Error("当前环境不支持复制");
  const active = document.activeElement instanceof HTMLElement ? document.activeElement : null;
  const textarea = document.createElement("textarea");
  textarea.value = value;
  textarea.setAttribute("readonly", "");
  textarea.setAttribute("aria-hidden", "true");
  textarea.style.position = "fixed";
  textarea.style.inset = "0 auto auto -9999px";
  textarea.style.opacity = "0";
  textarea.style.pointerEvents = "none";
  document.body.appendChild(textarea);

  let copied = false;
  try {
    textarea.focus({ preventScroll: true });
    textarea.select();
    textarea.setSelectionRange(0, value.length);
    copied = document.execCommand("copy");
  } finally {
    textarea.remove();
    active?.focus({ preventScroll: true });
  }
  if (!copied) throw new Error("浏览器拒绝复制");
}
