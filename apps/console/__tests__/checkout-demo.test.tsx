import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it } from "vitest";
import { buildPaymentOrderPayload, CheckoutDemo } from "@/components/checkout-demo";

afterEach(cleanup);

describe("checkout demo", () => {
  it("uses the backend payment contract without floating point yuan values", () => {
    expect(buildPaymentOrderPayload("alipay", 100)).toEqual({ payment_method: "alipay", amount: 10000 });
    expect(buildPaymentOrderPayload("wechat", 500)).toEqual({ payment_method: "wechat", amount: 50000 });
  });

  it("switches between Alipay and WeChat while preserving the selected amount", async () => {
    const user = userEvent.setup();
    render(<CheckoutDemo />);
    expect(screen.getByRole("complementary", { name: "支付宝付款示例" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /微信支付/ }));
    await user.click(screen.getByRole("button", { name: "¥500" }));
    expect(screen.getByRole("complementary", { name: "微信支付付款示例" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /确认微信支付/ })).toBeInTheDocument();
    expect(screen.queryByText("确认微信支付支付")).not.toBeInTheDocument();
    expect(screen.getByText("500.00")).toBeInTheDocument();
  });

  it("states clearly that the review checkout cannot charge users", async () => {
    const user = userEvent.setup();
    render(<CheckoutDemo />);
    await user.click(screen.getByRole("button", { name: /确认支付宝支付/ }));
    expect(screen.getByRole("status")).toHaveTextContent("不会发起真实支付宝扣款");
  });
});
