export type CheckoutEnvironment = "wechat" | "alipay" | "other";

export function detectCheckoutEnvironment(userAgent: string): CheckoutEnvironment {
  if (/MicroMessenger/i.test(userAgent)) return "wechat";
  if (/AlipayClient/i.test(userAgent)) return "alipay";
  return "other";
}

// Check the destination again at navigation time; browser UA is only a UI hint.
export function isTrustedCashierUrl(raw: string, orderNo: string, amountCents: number): boolean {
  if (!/^M\d{19}$/.test(orderNo) || !Number.isSafeInteger(amountCents) || amountCents < 100) return false;
  try {
    const url = new URL(raw);
    if (url.protocol !== "https:" || url.hostname !== "cashier.cardinfo.com.cn" ||
      url.port !== "" || url.username || url.password || url.hash ||
      url.pathname !== "/cashier/pages/hub/default/") return false;
    const keys = [...url.searchParams.keys()].sort();
    if (keys.join(",") !== "amount,mchOrderNo,token") return false;
    return Boolean(url.searchParams.get("token")) &&
      url.searchParams.get("mchOrderNo") === orderNo &&
      url.searchParams.get("amount") === (amountCents / 100).toFixed(2);
  } catch {
    return false;
  }
}

// Centralize the final browser navigation so checkout behavior can be tested without leaving JSDOM.
export function navigateToCashier(url: string): void {
  window.location.assign(url);
}
