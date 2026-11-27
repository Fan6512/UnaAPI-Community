import { describe, expect, it } from "vitest";
import { detectCheckoutEnvironment, isTrustedCashierUrl } from "@/lib/payment-environment";

const orderNo = "M1234567890123456789";
const cashier = "https://cashier.cardinfo.com.cn/cashier/pages/hub/default/?token=merchant-token&amount=1.00&mchOrderNo=" + orderNo;

describe("cashier environment", () => {
  it("uses app user agents for checkout behavior, not viewport dimensions", () => {
    expect(detectCheckoutEnvironment("Mozilla/5.0 MicroMessenger/8.0")).toBe("wechat");
    expect(detectCheckoutEnvironment("Mozilla/5.0 AlipayClient/10.6")).toBe("alipay");
    expect(detectCheckoutEnvironment("Mozilla/5.0 Chrome/140.0 Mobile")).toBe("other");
    expect(detectCheckoutEnvironment("Mozilla/5.0 Windows NT 10.0")).toBe("other");
  });

  it("accepts only the existing HTTPS Youqian cashier for the same order and amount", () => {
    expect(isTrustedCashierUrl(cashier, orderNo, 100)).toBe(true);
    expect(isTrustedCashierUrl(cashier.replace("https:", "http:"), orderNo, 100)).toBe(false);
    expect(isTrustedCashierUrl(cashier.replace("cashier.cardinfo.com.cn", "cashier.cardinfo.com.cn.evil.example"), orderNo, 100)).toBe(false);
    expect(isTrustedCashierUrl(cashier.replace("/cashier/pages/hub/default/", "/checkout/"), orderNo, 100)).toBe(false);
    expect(isTrustedCashierUrl(cashier, "M1234567890123456780", 100)).toBe(false);
    expect(isTrustedCashierUrl(cashier, orderNo, 200)).toBe(false);
    expect(isTrustedCashierUrl(cashier + "&url=https%3A%2F%2Fevil.example", orderNo, 100)).toBe(false);
    expect(isTrustedCashierUrl(cashier + "&token=duplicated", orderNo, 100)).toBe(false);
    expect(isTrustedCashierUrl(cashier + "#redirect", orderNo, 100)).toBe(false);
  });
});
