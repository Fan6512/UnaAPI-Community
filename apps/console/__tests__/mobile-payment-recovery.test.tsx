import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { RechargeForm } from "@/components/recharge-form";
import { navigateToCashier } from "@/lib/payment-environment";

vi.mock("@/lib/payment-environment", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/payment-environment")>();
  return { ...actual, navigateToCashier: vi.fn() };
});

const code = "UNA-7K2M-9Q4X-B3TD";
const oldNo = "M1234567890123456789";
const nextNo = "M1234567890123456790";
const token = "a".repeat(64);
const cashier = (orderNo: string, yuan: string) =>
  `https://cashier.cardinfo.com.cn/cashier/pages/hub/default/?token=test-only&amount=${yuan}&mchOrderNo=${orderNo}`;
const order = { order_no: oldNo, amount: 100, payment_method: "" as const, status: "pending" as const, payment_url: cashier(oldNo, "1.00") };
const methods = { recipient: "a***", methods: ["scan"], min_amount: 100, max_amount: 9_999_999_999 };

afterEach(() => {
  cleanup();
  sessionStorage.clear();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  vi.clearAllMocks();
});

it("restores a one-yuan order and reuses its original amount/method for replacement", async () => {
  sessionStorage.setItem(`una-recharge:${code}`, JSON.stringify({ order, token }));
  const fetcher = vi.fn(async (url: string, init?: RequestInit) => {
    if (url.endsWith("/resolve")) return Response.json(methods);
    if (url.endsWith("/status")) return Response.json({ order });
    if (url.endsWith("/orders")) {
      expect(JSON.parse(String(init?.body))).toEqual({ code, amount: 100 });
      return Response.json({ order: { ...order, order_no: nextNo, payment_url: cashier(nextNo, "1.00") }, status_token: "b".repeat(64) });
    }
    throw new Error(`Unexpected request ${url}`);
  });
  vi.stubGlobal("fetch", fetcher);
  render(<RechargeForm publicCode={code} />);

  expect(await screen.findByTitle("付款二维码")).toBeInTheDocument();
  expect(screen.getByRole("textbox", { name: "自定义充值金额" })).toHaveValue("1.00");
  await waitFor(() => expect(screen.getByRole("button", { name: "重新生成付款码" })).toBeDisabled());
  fireEvent.click(screen.getByText("无法再次扫码？"));
  fireEvent.click(screen.getByRole("checkbox", { name: "我确认尚未付款" }));
  await waitFor(() => expect(screen.getByRole("button", { name: "重新生成付款码" })).toBeEnabled());
  fireEvent.click(screen.getByRole("button", { name: "重新生成付款码" }));
  await waitFor(() => expect(fetcher.mock.calls.filter(([url]) => url.endsWith("/orders"))).toHaveLength(1));
  expect(JSON.parse(sessionStorage.getItem(`una-recharge:${code}`)!).order.amount).toBe(100);
});

it.each([
  ["wechat", "Mozilla/5.0 MicroMessenger/8.0"],
  ["alipay", "Mozilla/5.0 AlipayClient/10.6"],
])("shows 立即支付 before creation and navigates after one click in %s", async (_, ua) => {
  vi.spyOn(window.navigator, "userAgent", "get").mockReturnValue(ua);
  const fetcher = vi.fn(async (url: string) =>
    url.endsWith("/resolve") ? Response.json(methods) :
      Response.json({ order, status_token: token }));
  vi.stubGlobal("fetch", fetcher);

  render(<RechargeForm publicCode={code} />);
  const payButton = await screen.findByRole("button", { name: "立即支付" });
  await waitFor(() => expect(payButton).toBeEnabled());
  expect(screen.queryByRole("button", { name: "生成付款码" })).not.toBeInTheDocument();
  fireEvent.change(screen.getByRole("textbox", { name: "自定义充值金额" }), { target: { value: "1.00" } });
  fireEvent.click(payButton);
  await waitFor(() => expect(vi.mocked(navigateToCashier)).toHaveBeenCalledWith(order.payment_url));
  expect(fetcher.mock.calls.filter(([url]) => url.endsWith("/orders"))).toHaveLength(1);
  expect(JSON.parse(sessionStorage.getItem(`una-recharge:${code}`)!).token).toBe(token);
});

it("does not auto-redirect a restored pending order; payer chooses to continue", async () => {
  vi.spyOn(window.navigator, "userAgent", "get").mockReturnValue("Mozilla/5.0 MicroMessenger/8.0");
  sessionStorage.setItem(`una-recharge:${code}`, JSON.stringify({ order, token }));
  const fetcher = vi.fn(async (url: string) =>
    url.endsWith("/resolve") ? Response.json(methods) :
      Response.json({ order }));
  vi.stubGlobal("fetch", fetcher);
  render(<RechargeForm publicCode={code} />);
  expect(await screen.findByRole("button", { name: "立即支付" })).toBeInTheDocument();
  expect(vi.mocked(navigateToCashier)).not.toHaveBeenCalled();
  expect(fetcher.mock.calls.filter(([url]) => url.endsWith("/orders"))).toHaveLength(0);
});

it("ignores corrupted old session data without disabling a fresh in-app payment", async () => {
  vi.spyOn(window.navigator, "userAgent", "get").mockReturnValue("Mozilla/5.0 MicroMessenger/8.0");
  sessionStorage.setItem(`una-recharge:${code}`, "{not-json");
  vi.stubGlobal("fetch", vi.fn(async () => Response.json(methods)));
  render(<RechargeForm publicCode={code} />);
  expect(await screen.findByRole("button", { name: "立即支付" })).toBeInTheDocument();
});

it("falls back to a visible QR if sessionStorage refuses to save", async () => {
  vi.spyOn(window.navigator, "userAgent", "get").mockReturnValue("Mozilla/5.0 MicroMessenger/8.0");
  vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => { throw new Error("storage blocked"); });
  const fetcher = vi.fn(async (url: string) =>
    url.endsWith("/resolve") ? Response.json(methods) :
      Response.json({ order, status_token: token }));
  vi.stubGlobal("fetch", fetcher);

  render(<RechargeForm publicCode={code} />);
  await waitFor(() => expect(screen.getByRole("button", { name: "立即支付" })).toBeEnabled());
  fireEvent.change(screen.getByRole("textbox", { name: "自定义充值金额" }), { target: { value: "1.00" } });
  fireEvent.click(screen.getByRole("button", { name: "立即支付" }));
  expect(await screen.findByTitle("付款二维码")).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "立即支付" })).not.toBeInTheDocument();
  expect(screen.getByText(/已切换二维码/)).toBeInTheDocument();
  expect(vi.mocked(navigateToCashier)).not.toHaveBeenCalled();
});


const untrustedOrder = {
  ...order,
  payment_url: "https://evil.example/collect?amount=1.00&mchOrderNo=" + oldNo,
};

it.each([
  ["desktop", "Mozilla/5.0 Windows NT 10.0"],
  ["wechat", "Mozilla/5.0 MicroMessenger/8.0"],
])("does not expose an untrusted cashier URL in redirects OR QR on %s", async (name, ua) => {
  vi.spyOn(window.navigator, "userAgent", "get").mockReturnValue(ua);
  const fetcher = vi.fn(async (url: string) =>
    url.endsWith("/resolve") ? Response.json(methods) :
      Response.json({ order: untrustedOrder, status_token: token }));
  vi.stubGlobal("fetch", fetcher);
  render(<RechargeForm publicCode={code} />);
  const initialCta = name === "wechat" ? "立即支付" : "生成付款码";
  await waitFor(() => expect(screen.getByRole("button", { name: initialCta })).toBeEnabled());
  fireEvent.change(screen.getByRole("textbox", { name: "自定义充值金额" }), { target: { value: "1.00" } });
  fireEvent.click(screen.getByRole("button", { name: initialCta }));
  expect(await screen.findByRole("alert")).toHaveTextContent("支付链接安全校验失败");
  expect(screen.queryByTitle("付款二维码")).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "在当前设备打开收银台" })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "立即支付" })).not.toBeInTheDocument();
  expect(vi.mocked(navigateToCashier)).not.toHaveBeenCalled();
  expect(fetcher.mock.calls.filter(([url]) => url.endsWith("/orders"))).toHaveLength(1);
});

it("blocks restored untrusted pending orders in every checkout surface", async () => {
  vi.spyOn(window.navigator, "userAgent", "get").mockReturnValue("Mozilla/5.0 AlipayClient/10.6");
  sessionStorage.setItem(`una-recharge:${code}`, JSON.stringify({ order: untrustedOrder, token }));
  vi.stubGlobal("fetch", vi.fn(async (url: string) =>
    url.endsWith("/resolve") ? Response.json(methods) : Response.json({ order: untrustedOrder })));
  render(<RechargeForm publicCode={code} />);
  expect(await screen.findByRole("alert")).toHaveTextContent("支付链接安全校验失败");
  expect(screen.queryByTitle("付款二维码")).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "立即支付" })).not.toBeInTheDocument();
  expect(vi.mocked(navigateToCashier)).not.toHaveBeenCalled();
});

it("rechecks cashier trust for replacement order after an unsafe one, without a page reload", async () => {
  vi.spyOn(window.navigator, "userAgent", "get").mockReturnValue("Mozilla/5.0 MicroMessenger/8.0");
  sessionStorage.setItem(`una-recharge:${code}`, JSON.stringify({ order: untrustedOrder, token }));
  const nextOrder = { ...order, order_no: nextNo, payment_url: cashier(nextNo, "1.00") };
  const fetcher = vi.fn(async (url: string) => {
    if (url.endsWith("/resolve")) return Response.json(methods);
    if (url.endsWith("/status")) return Response.json({ order: untrustedOrder });
    if (url.endsWith("/orders")) return Response.json({ order: nextOrder, status_token: "b".repeat(64) });
    throw new Error("Unexpected fetch");
  });
  vi.stubGlobal("fetch", fetcher);
  render(<RechargeForm publicCode={code} />);
  expect(await screen.findByRole("alert")).toHaveTextContent("支付链接安全校验失败");
  fireEvent.click(screen.getByText("无法再次扫码？"));
  fireEvent.click(screen.getByRole("checkbox", { name: "我确认尚未付款" }));
  fireEvent.click(screen.getByRole("button", { name: "重新生成付款码" }));
  const pay = await screen.findByRole("button", { name: "立即支付" });
  expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  expect(screen.queryByTitle("付款二维码")).not.toBeInTheDocument();
  expect(vi.mocked(navigateToCashier)).not.toHaveBeenCalled();
  expect(fetcher.mock.calls.filter(([url]) => url.endsWith("/orders"))).toHaveLength(1);
  fireEvent.click(pay);
  expect(vi.mocked(navigateToCashier)).toHaveBeenCalledWith(nextOrder.payment_url);
  expect(fetcher.mock.calls.filter(([url]) => url.endsWith("/orders"))).toHaveLength(1);
});


it("restores editable amount selection after cancelling an in-app cashier and returning in the same tab", async () => {
  vi.spyOn(window.navigator, "userAgent", "get").mockReturnValue("Mozilla/5.0 MicroMessenger/8.0");
  const second = { ...order, amount: 2000, order_no: nextNo, payment_url: cashier(nextNo, "20.00") };
  const fetcher = vi.fn(async (url: string, init?: RequestInit) => {
    if (url.endsWith("/resolve")) return Response.json(methods);
    if (url.endsWith("/status")) return Response.json({ order });
    if (url.endsWith("/orders")) {
      const amount = JSON.parse(String(init?.body)).amount;
      return Response.json({ order: amount === 100 ? order : second, status_token: amount === 100 ? token : "b".repeat(64) });
    }
    throw new Error("Unexpected request " + url);
  });
  vi.stubGlobal("fetch", fetcher);
  render(<RechargeForm publicCode={code} />);
  const pay = await screen.findByRole("button", { name: "立即支付" });
  await waitFor(() => expect(pay).toBeEnabled());
  fireEvent.change(screen.getByRole("textbox", { name: "自定义充值金额" }), { target: { value: "1.00" } });
  fireEvent.click(pay);
  await waitFor(() => expect(vi.mocked(navigateToCashier)).toHaveBeenCalledWith(order.payment_url));
  await waitFor(() => expect(screen.getByRole("button", { name: "重新选择金额" })).toBeInTheDocument());

  fireEvent(window, new Event("pagehide"));
  fireEvent(window, new Event("pageshow"));
  await waitFor(() => expect(screen.getByRole("textbox", { name: "自定义充值金额" })).toBeEnabled());
  expect(screen.getByRole("textbox", { name: "自定义充值金额" })).toHaveValue("");
  expect(screen.getByRole("button", { name: "¥20" })).toBeEnabled();
  expect(screen.queryByRole("button", { name: "重新选择金额" })).not.toBeInTheDocument();
  expect(sessionStorage.getItem(`una-recharge:${code}`)).toBeNull();
  expect(JSON.parse(sessionStorage.getItem(`una-recharge:${code}:previous`)!)[0]).toEqual({order_no: oldNo, amount: 100, token});
  fireEvent.click(screen.getByRole("button", { name: "¥20" }));
  fireEvent.click(screen.getByRole("button", { name: "立即支付" }));
  await waitFor(() => expect(vi.mocked(navigateToCashier)).toHaveBeenCalledWith(second.payment_url));
  const postCalls = fetcher.mock.calls.filter(([url]) => url.endsWith("/orders"));
  expect(postCalls).toHaveLength(2);
  expect(postCalls.map(([, opts]) => JSON.parse(String(opts?.body)).amount)).toEqual([100, 2000]);
});

it("clears a restored cashier handoff when status is still pending", async () => {
  vi.spyOn(window.navigator, "userAgent", "get").mockReturnValue("Mozilla/5.0 AlipayClient/10.6");
  sessionStorage.setItem(`una-recharge:${code}`, JSON.stringify({ order, token, cashier_handoff: true }));
  const fetcher = vi.fn(async (url: string) =>
    url.endsWith("/resolve") ? Response.json(methods) : Response.json({ order }));
  vi.stubGlobal("fetch", fetcher);
  render(<RechargeForm publicCode={code} />);
  await waitFor(() => expect(sessionStorage.getItem(`una-recharge:${code}`)).toBeNull());
  expect(screen.getByRole("button", { name: "¥10" })).toBeEnabled();
  expect(screen.getByRole("textbox", { name: "自定义充值金额" })).toHaveValue("");
  expect(fetcher.mock.calls.filter(([url]) => url.endsWith("/orders"))).toHaveLength(0);
  expect(vi.mocked(navigateToCashier)).not.toHaveBeenCalled();
});

it.each(["paid", "credited"] as const)("does not discard a %s payment on return", async status => {
  vi.spyOn(window.navigator, "userAgent", "get").mockReturnValue("Mozilla/5.0 MicroMessenger/8.0");
  sessionStorage.setItem(`una-recharge:${code}`, JSON.stringify({ order, token, cashier_handoff: true }));
  const onCredited = vi.fn();
  vi.stubGlobal("fetch", vi.fn(async (url: string) =>
    url.endsWith("/resolve") ? Response.json(methods) : Response.json({ order: { ...order, status } })));
  render(<RechargeForm publicCode={code} onCredited={onCredited} />);
  await waitFor(() => {
    if (status === "credited") expect(screen.getAllByText("充值已到账").length).toBeGreaterThan(0);
    else expect(screen.getByText("付款已确认，正在到账")).toBeInTheDocument();
  });
  expect(screen.queryByRole("button", { name: "立即支付" })).not.toBeInTheDocument();
  if (status === "paid") expect(screen.getByRole("textbox", { name: "自定义充值金额" })).toBeDisabled();
  else expect(screen.getByRole("button", { name: "继续充值" })).toBeInTheDocument();
  expect(sessionStorage.getItem(`una-recharge:${code}`)).not.toBeNull();
  if (status === "credited") expect(onCredited).toHaveBeenCalledTimes(1);
});

it("lets a user exit a legacy pending payment without repeating the same fixed amount", async () => {
  sessionStorage.setItem(`una-recharge:${code}`, JSON.stringify({ order, token }));
  vi.stubGlobal("fetch", vi.fn(async (url: string) =>
    url.endsWith("/resolve") ? Response.json(methods) : Response.json({ order })));
  render(<RechargeForm publicCode={code} />);
  expect(await screen.findByRole("button", { name: "重新选择金额" })).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "重新选择金额" }));
  expect(screen.queryByTitle("付款二维码")).not.toBeInTheDocument();
  expect(screen.getByRole("button", { name: "¥50" })).toBeEnabled();
  expect(screen.getByRole("textbox", { name: "自定义充值金额" })).toHaveValue("");
});


it.each([
  ["malformed prior history", "malformed"],
  ["rejected prior history write", "write"],
] as const)("does not revive an abandoned order after reload when %s", async (_, failure) => {
  const activeKey = `una-recharge:${code}`;
  const historyKey = `${activeKey}:previous`;
  sessionStorage.setItem(activeKey, JSON.stringify({ order, token }));
  if (failure === "malformed") sessionStorage.setItem(historyKey, "{broken-json");

  const fetcher = vi.fn(async (url: string) =>
    url.endsWith("/resolve") ? Response.json(methods) : Response.json({ order }));
  vi.stubGlobal("fetch", fetcher);
  const view = render(<RechargeForm publicCode={code} />);
  const reset = await screen.findByRole("button", { name: "重新选择金额" });
  if (failure === "write") {
    const original = Storage.prototype.setItem;
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(function (this: Storage, key: string, value: string) {
      if (key === historyKey) throw new Error("QuotaExceededError");
      return original.call(this, key, value);
    });
  }
  fireEvent.click(reset);

  expect(sessionStorage.getItem(activeKey)).toBeNull();
  expect(screen.queryByTitle("付款二维码")).not.toBeInTheDocument();
  expect(screen.getByRole("textbox", { name: "自定义充值金额" })).toBeEnabled();
  view.unmount();

  // A fresh mount must not silently restore the just-abandoned old pending order.
  render(<RechargeForm publicCode={code} />);
  await waitFor(() => expect(screen.getByRole("button", { name: "¥20" })).toBeEnabled());
  expect(screen.queryByTitle("付款二维码")).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "重新选择金额" })).not.toBeInTheDocument();
  expect(screen.getByRole("textbox", { name: "自定义充值金额" })).toHaveValue("");
  expect(sessionStorage.getItem(activeKey)).toBeNull();
  expect(fetcher.mock.calls.filter(([url]) => url.endsWith("/orders"))).toHaveLength(0);
});


it("keeps a single unified cashier when return finishes before payment methods resolve", async () => {
  vi.spyOn(window.navigator, "userAgent", "get").mockReturnValue("Mozilla/5.0 MicroMessenger/8.0");
  const activeKey = `una-recharge:${code}`;
  sessionStorage.setItem(activeKey, JSON.stringify({ order, token, cashier_handoff: true }));
  let releaseMethods!: (response: Response) => void;
  const pendingMethods = new Promise<Response>(resolve => { releaseMethods = resolve; });
  const newOrder = { ...order, order_no: nextNo, amount: 2000, payment_url: cashier(nextNo, "20.00") };
  const fetcher = vi.fn(async (url: string, init?: RequestInit) => {
    if (url.endsWith("/resolve")) return pendingMethods;
    if (url.endsWith("/status")) return Response.json({ order });
    if (url.endsWith("/orders")) {
      expect(JSON.parse(String(init?.body))).toEqual({ code, amount: 2000 });
      return Response.json({ order: newOrder, status_token: "b".repeat(64) });
    }
    throw new Error("Unexpected " + url);
  });
  vi.stubGlobal("fetch", fetcher);
  render(<RechargeForm publicCode={code} />);
  await waitFor(() => expect(sessionStorage.getItem(activeKey)).toBeNull());
  expect(screen.getByText("微信 / 支付宝", { selector: ".checkout-scan-support b" })).toBeInTheDocument();
  expect(screen.queryByText("暂未开放")).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "支付宝" })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "微信支付" })).not.toBeInTheDocument();
  expect(screen.queryByText(/友钱|有钱/)).not.toBeInTheDocument();
  const action = screen.getByRole("button", { name: "立即支付" });
  expect(action).toBeDisabled(); // still waiting for the backend method list
  releaseMethods(Response.json(methods));
  // Returning from a cancelled payment resets the amount, so no payment
  // button may become enabled until the payer explicitly picks a new amount.
  expect(action).toBeDisabled();
  fireEvent.click(screen.getByRole("button", { name: "¥20" }));
  await waitFor(() => expect(action).toBeEnabled());
  fireEvent.click(action);
  await waitFor(() => expect(vi.mocked(navigateToCashier)).toHaveBeenCalledWith(newOrder.payment_url));
  expect(fetcher.mock.calls.filter(([url]) => url.endsWith("/orders"))).toHaveLength(1);
});

it("keeps anonymous aggregate payment even when a restored order used a legacy explicit method", async () => {
  vi.spyOn(window.navigator, "userAgent", "get").mockReturnValue("Mozilla/5.0 AlipayClient/10.6");
  const legacyOrder = { ...order, payment_method: "alipay" as const };
  sessionStorage.setItem(`una-recharge:${code}`, JSON.stringify({ order: legacyOrder, token }));
  const fetcher = vi.fn(async (url: string) =>
    url.endsWith("/resolve") ? Response.json(methods) : Response.json({ order: legacyOrder }));
  vi.stubGlobal("fetch", fetcher);
  render(<RechargeForm publicCode={code} />);
  expect(await screen.findByRole("button", { name: "立即支付" })).toBeInTheDocument();
  expect(screen.getByText("微信 / 支付宝", { selector: ".checkout-scan-support b" })).toBeInTheDocument();
  expect(screen.queryByText("暂未开放")).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "支付宝" })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "微信支付" })).not.toBeInTheDocument();
  expect(screen.queryByText(/友钱|有钱/)).not.toBeInTheDocument();
});
