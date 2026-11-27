import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { RechargeForm } from "@/components/recharge-form";

// Successful order fixtures must satisfy the same trust contract as production cashier URLs.
const cashierUrl = (orderNo: string, cents: number) =>
  `https://cashier.cardinfo.com.cn/cashier/pages/hub/default/?token=test-only&amount=${(cents / 100).toFixed(2)}&mchOrderNo=${orderNo}`;


afterEach(() => { cleanup(); vi.useRealTimers(); vi.unstubAllGlobals(); });

it("accepts a custom one-yuan recharge, rejects less, and retains preset amounts", async () => {
  const fetcher = vi.fn(async (url: string, init?: RequestInit) => {
    if (url.endsWith("/methods")) return Response.json({ methods: ["scan"] });
    expect(JSON.parse(String(init?.body))).toEqual({ amount: 100 });
    return Response.json({ order_no: "M1234567890123456789", payment_method: "", amount: 100, status: "pending", payment_url: cashierUrl("M1234567890123456789", 100) });
  });
  vi.stubGlobal("fetch", fetcher);
  render(<RechargeForm />);
  const input = screen.getByRole("textbox", { name: "自定义充值金额" });
  await waitFor(() => expect(screen.getByRole("button", { name: "生成付款码" })).toBeEnabled());
  for (const amount of [10, 20, 50, 100, 200, 500]) {
    expect(screen.getByRole("button", { name: `¥${amount}` })).toBeInTheDocument();
  }
  expect(screen.queryByRole("button", { name: "¥1" })).not.toBeInTheDocument();
  fireEvent.change(input, { target: { value: "0.99" } });
  expect(screen.getByText("最低充值金额为 1 元")).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "生成付款码" })).toBeDisabled();
  fireEvent.click(screen.getByRole("button", { name: "生成付款码" }));
  expect(fetcher).toHaveBeenCalledTimes(1);
  fireEvent.change(input, { target: { value: "1.00" } });
  fireEvent.click(screen.getByRole("button", { name: "生成付款码" }));
  await waitFor(() => expect(screen.getByTitle("付款二维码")).toBeInTheDocument());
  expect(fetcher).toHaveBeenCalledTimes(2);
});

it("shows generation feedback without a placeholder QR and permits retry after failure", async () => {
  let resolve!: (response: Response) => void;
  const pending = new Promise<Response>((done) => { resolve = done; });
  vi.stubGlobal("fetch", vi.fn(async (url: string) => url.endsWith("/methods") ? Response.json({ methods: ["scan"] }) : pending));
  render(<RechargeForm />);
  await waitFor(() => expect(screen.getByRole("button", { name: "生成付款码" })).toBeEnabled());
  fireEvent.click(screen.getByRole("button", { name: "生成付款码" }));
  expect(screen.getByRole("button", { name: "生成中..." })).toBeDisabled();
  expect(document.querySelector(".checkout-qr-wrap")).not.toBeInTheDocument();
  await act(async () => { resolve(new Response(null, { status: 503 })); });
  expect(screen.getByText("创建支付订单失败，请稍后重试")).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "生成付款码" })).toBeEnabled();
});

it("offers one aggregate QR without choosing or pre-filling the actual payment method", async () => {
  const fetcher = vi.fn(async (url: string, init?: RequestInit) => {
    if (url.endsWith("/methods")) return Response.json({ methods: ["scan"] });
    expect(JSON.parse(String(init?.body))).toEqual({ amount: 10000 });
    return Response.json({ order_no: "M1234567890123456789", payment_method: "", amount: 10000, status: "pending", payment_url: cashierUrl("M1234567890123456789", 10000) });
  });
  vi.stubGlobal("fetch", fetcher);
  render(<RechargeForm />);
  await waitFor(() => expect(screen.getByRole("button", { name: "生成付款码" })).toBeEnabled());
  expect(screen.queryByRole("button", { name: /推荐使用支付宝/ })).not.toBeInTheDocument();
  expect(screen.getByText("打开任一 App 扫一扫", { exact: false })).toBeInTheDocument();
  expect(document.querySelector(".checkout-qr-wrap")).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "生成付款码" }));
  await waitFor(() => expect(screen.getByTitle("付款二维码")).toBeInTheDocument());
  expect(screen.getByText("使用微信或支付宝扫一扫")).toBeInTheDocument();
  expect(document.querySelector(".checkout-retry")).not.toHaveAttribute("open");
});

it("restores the login session when payment methods returns 401", async () => {
  const assign = vi.fn();
  const browserWindow = window;
  vi.stubGlobal("window", {
    ...browserWindow,
    addEventListener: browserWindow.addEventListener.bind(browserWindow),
    removeEventListener: browserWindow.removeEventListener.bind(browserWindow),
    location: { href: browserWindow.location.href, assign },
  });
  const fetcher = vi.fn(async () => new Response(null, { status: 401 }));
  vi.stubGlobal("fetch", fetcher);
  await act(async () => { render(<RechargeForm />); });
  expect(assign).toHaveBeenCalledWith("/api/auth/session?return=/console/billing");
  expect(screen.getByRole("button", { name: "确认支付宝支付" })).toBeDisabled();
  expect(fetcher).toHaveBeenCalledTimes(1);
});

it("creates a distinct payment QR with exact integer cents and blocks duplicate submission", async () => {
  const fetcher = vi.fn(async (url: string, init?: RequestInit) => {
    if (url.endsWith("/methods")) return Response.json({ methods: ["alipay", "wechat"] });
    const body = JSON.parse(String(init?.body));
    expect(body).toEqual({ payment_method: "alipay", amount: 1029 });
    return Response.json({ order_no: "M1234567890123456789", payment_method: "alipay", amount: 1029, status: "pending", payment_url: "https://cashier.cardinfo.com.cn/cashier/pages/hub/default/?token=test-only&amount=10.29&mchOrderNo=M1234567890123456789" });
  });
  vi.stubGlobal("fetch", fetcher);
  render(<RechargeForm />);
  const submit = screen.getByRole("button", { name: "确认支付宝支付" });
  await waitFor(() => expect(submit).toBeEnabled());
  fireEvent.change(screen.getByPlaceholderText("或输入自定义金额（最低 1 元）"), { target: { value: "10.29" } });
  fireEvent.click(submit);
  await waitFor(() => expect(screen.getByTitle("付款二维码")).toBeInTheDocument());
  expect(screen.queryByRole("button", { name: "等待付款确认" })).not.toBeInTheDocument();
  expect(screen.getByText("等待付款确认")).toBeInTheDocument();
  expect(fetcher).toHaveBeenCalledTimes(2);
  expect(screen.getByPlaceholderText("或输入自定义金额（最低 1 元）")).toBeDisabled();
  expect(screen.getByRole("button", { name: "¥20" })).toBeDisabled();
  fireEvent.change(screen.getByPlaceholderText("或输入自定义金额（最低 1 元）"), { target: { value: "20.00" } });
  expect(screen.getByTitle("付款二维码")).toBeInTheDocument();
  expect(screen.getByText("10.29", { exact: false })).toBeInTheDocument();
});

it("does not submit or show a payable QR when no payment methods are enabled", async () => {
  const fetcher = vi.fn(async () => Response.json({ methods: [] }));
  vi.stubGlobal("fetch", fetcher);
  render(<RechargeForm />);
  await waitFor(() => expect(fetcher).toHaveBeenCalledTimes(1));
  expect(screen.getByRole("button", { name: "确认支付宝支付" })).toBeDisabled();
  expect(screen.queryByTitle("付款二维码")).not.toBeInTheDocument();
});

it("shows credited only after the owned order status confirms it", async () => {
  vi.useFakeTimers();
  const order_no = "M1234567890123456789";
  const fetcher = vi.fn(async (url: string) => {
    if (url.endsWith("/methods")) return Response.json({ methods: ["alipay"] });
    if (url === "/api/payments/orders") return Response.json({ order_no, payment_method: "alipay", amount: 10000, status: "pending", payment_url: cashierUrl(order_no, 10000) });
    return Response.json({ order_no, status: "credited" });
  });
  vi.stubGlobal("fetch", fetcher);
  const onCredited = vi.fn();
  const view = render(<RechargeForm onCredited={onCredited} />);
  await act(async () => {});
  await act(async () => { fireEvent.click(screen.getByRole("button", { name: "确认支付宝支付" })); });
  expect(screen.getByTitle("付款二维码")).toBeInTheDocument();
  expect(screen.queryByText("充值已到账")).not.toBeInTheDocument();
  await act(async () => { await vi.advanceTimersByTimeAsync(5000); });
  expect(screen.queryByTitle("付款二维码")).not.toBeInTheDocument();
  expect(screen.getAllByText("充值已到账").length).toBeGreaterThan(0);
  expect(onCredited).toHaveBeenCalledTimes(1);
  view.rerender(<RechargeForm onCredited={() => onCredited()} />);
  expect(onCredited).toHaveBeenCalledTimes(1);
  expect(screen.getByRole("button", { name: "继续充值" })).toBeInTheDocument();
  expect(fetcher).toHaveBeenCalledWith(`/api/payments/orders/${order_no}`, { cache: "no-store" });
});

it("requires unpaid confirmation and creates a new order after checking the old order", async () => {
  const oldNo = "M1234567890123456789";
  const newNo = "M1234567890123456790";
  let creates = 0;
  const fetcher = vi.fn(async (url: string) => {
    if (url.endsWith("/methods")) return Response.json({ methods: ["alipay"] });
    if (url === "/api/payments/orders") {
      const order_no = ++creates === 1 ? oldNo : newNo;
      return Response.json({ order_no, payment_method: "alipay", amount: 10000, status: "pending", payment_url: cashierUrl(order_no, 10000) });
    }
    return Response.json({ order_no: oldNo, status: "pending" });
  });
  vi.stubGlobal("fetch", fetcher);
  render(<RechargeForm />);
  await waitFor(() => expect(screen.getByRole("button", { name: "确认支付宝支付" })).toBeEnabled());
  fireEvent.click(screen.getByRole("button", { name: "确认支付宝支付" }));
  await waitFor(() => expect(screen.getByTitle("付款二维码")).toBeInTheDocument());
  const oldQr = screen.getByTitle("付款二维码").parentElement!.innerHTML;
  expect(screen.getByRole("button", { name: "重新生成付款码" })).toBeDisabled();
  fireEvent.click(screen.getByText("无法再次扫码？"));
  fireEvent.click(screen.getByRole("checkbox", { name: "我确认尚未付款" }));
  fireEvent.click(screen.getByRole("button", { name: "重新生成付款码" }));
  fireEvent.click(screen.getByRole("button", { name: "重新生成付款码" }));
  await waitFor(() => expect(screen.getByText("已生成新付款码，请仅使用新码付款")).toBeInTheDocument());
  expect(creates).toBe(2);
  expect(fetcher.mock.calls.map(([url]) => url)).toEqual(["/api/payments/methods", "/api/payments/orders", `/api/payments/orders/${oldNo}`, "/api/payments/orders"]);
  expect(screen.getByTitle("付款二维码").parentElement!.innerHTML).not.toEqual(oldQr);
  expect(screen.getByLabelText("我确认尚未付款")).not.toBeChecked();
});

it.each(["paid", "credited"])("does not create a replacement when the previous order is %s", async (status) => {
  const order_no = "M1234567890123456789";
  const fetcher = vi.fn(async (url: string) => {
    if (url.endsWith("/methods")) return Response.json({ methods: ["alipay"] });
    if (url === "/api/payments/orders") return Response.json({ order_no, payment_method: "alipay", amount: 10000, status: "pending", payment_url: cashierUrl("M1234567890123456789", 10000) });
    return Response.json({ order_no, status });
  });
  vi.stubGlobal("fetch", fetcher);
  render(<RechargeForm />);
  await waitFor(() => expect(screen.getByRole("button", { name: "确认支付宝支付" })).toBeEnabled());
  fireEvent.click(screen.getByRole("button", { name: "确认支付宝支付" }));
  await waitFor(() => expect(screen.getByLabelText("我确认尚未付款")).toBeEnabled());
  // 等待首笔创建结束，再验证重新生成；复选框本身不表示异步创建已结束。
  await waitFor(() => expect(screen.queryByRole("button", { name: "生成中..." })).not.toBeInTheDocument());
  fireEvent.click(screen.getByText("无法再次扫码？"));
  fireEvent.click(screen.getByRole("checkbox", { name: "我确认尚未付款" }));
  fireEvent.click(screen.getByRole("button", { name: "重新生成付款码" }));
  await waitFor(() => expect(screen.queryByRole("button", { name: "重新生成付款码" })).not.toBeInTheDocument());
  expect(fetcher.mock.calls.filter(([url]) => url === "/api/payments/orders")).toHaveLength(1);
  expect(screen.queryByTitle("付款二维码")).not.toBeInTheDocument();
  if (status === "paid") expect(screen.getByText("付款已确认，正在到账")).toBeInTheDocument();
});

it("keeps the previous QR and does not create a new order when status lookup fails", async () => {
  const order_no = "M1234567890123456789";
  const fetcher = vi.fn(async (url: string) => {
    if (url.endsWith("/methods")) return Response.json({ methods: ["alipay"] });
    if (url === "/api/payments/orders") return Response.json({ order_no, payment_method: "alipay", amount: 10000, status: "pending", payment_url: cashierUrl("M1234567890123456789", 10000) });
    return new Response(null, { status: 503 });
  });
  vi.stubGlobal("fetch", fetcher);
  render(<RechargeForm />);
  await waitFor(() => expect(screen.getByRole("button", { name: "确认支付宝支付" })).toBeEnabled());
  fireEvent.click(screen.getByRole("button", { name: "确认支付宝支付" }));
  await waitFor(() => expect(screen.getByTitle("付款二维码")).toBeInTheDocument());
  fireEvent.click(screen.getByText("无法再次扫码？"));
  fireEvent.click(screen.getByRole("checkbox", { name: "我确认尚未付款" }));
  fireEvent.click(screen.getByRole("button", { name: "重新生成付款码" }));
  await waitFor(() => expect(screen.getByText("未能重新生成付款码，请等待到账确认或联系客服")).toBeInTheDocument());
  expect(screen.getByTitle("付款二维码")).toBeInTheDocument();
  expect(fetcher.mock.calls.filter(([url]) => url === "/api/payments/orders")).toHaveLength(1);
});

it.each(["lookup", "creation"])("preserves late credit during replacement %s", async (stage) => {
  vi.useFakeTimers();
  const oldNo = "M1234567890123456789";
  const newNo = "M1234567890123456790";
  let creates = 0;
  let reads = 0;
  let resolveDelayed!: (value: Response) => void;
  const delayed = new Promise<Response>((resolve) => { resolveDelayed = resolve; });
  const payment = (order_no: string) => Response.json({ order_no, payment_method: "alipay", amount: 10000, status: "pending", payment_url: cashierUrl(order_no, 10000) });
  const fetcher = vi.fn(async (url: string) => {
    if (url.endsWith("/methods")) return Response.json({ methods: ["alipay"] });
    if (url === "/api/payments/orders") {
      creates++;
      return creates === 1 ? payment(oldNo) : delayed;
    }
    reads++;
    return reads === 1 ? stage === "lookup" ? delayed : Response.json({ order_no: oldNo, status: "pending" })
      : Response.json({ order_no: oldNo, status: "credited" });
  });
  vi.stubGlobal("fetch", fetcher);
  await act(async () => { render(<RechargeForm />); });
  await act(async () => { fireEvent.click(screen.getByRole("button", { name: "确认支付宝支付" })); });
  fireEvent.click(screen.getByText("无法再次扫码？"));
  fireEvent.click(screen.getByRole("checkbox", { name: "我确认尚未付款" }));
  await act(async () => { fireEvent.click(screen.getByRole("button", { name: "重新生成付款码" })); });
  await act(async () => { await vi.advanceTimersByTimeAsync(5000); });
  expect(screen.getAllByText("充值已到账").length).toBeGreaterThan(0);
  await act(async () => { resolveDelayed(stage === "lookup" ? Response.json({ order_no: oldNo, status: "pending" }) : payment(newNo)); });
  expect(creates).toBe(stage === "lookup" ? 1 : 2);
  expect(screen.queryByTitle("付款二维码")).not.toBeInTheDocument();
  expect(screen.queryByText("已生成新付款码，请仅使用新码付款")).not.toBeInTheDocument();
  expect(screen.getAllByText("充值已到账").length).toBeGreaterThan(0);
});
