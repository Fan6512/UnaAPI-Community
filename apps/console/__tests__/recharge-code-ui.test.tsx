import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { PublicRecharge } from "@/components/public-recharge";
import { RechargeForm } from "@/components/recharge-form";
import { RechargeCodePanel } from "@/components/recharge-code-panel";
import { copyText } from "@/lib/copy-text";

vi.mock("@/lib/copy-text", () => ({ copyText: vi.fn(async () => {}) }));

afterEach(() => { cleanup(); sessionStorage.clear(); vi.useRealTimers(); vi.unstubAllGlobals(); vi.restoreAllMocks(); });
const code = "UNA-7K2M-9Q4X-B3TD";
const lookup = { recipient: "a***", methods: ["scan"], min_amount: 100, max_amount: 9_999_999_999 };
const order = { order_no: "M1234567890123456789", amount: 10000, payment_url: "https://cashier.cardinfo.com.cn/cashier/pages/hub/default/?token=test-only&amount=100.00&mchOrderNo=M1234567890123456789", status: "pending", payment_method: "" };
const token = "a".repeat(64);

it("accepts code input without login, resolves recipient without displaying identity, generates actual QR and polls with order credential", async () => {
  vi.useFakeTimers();
  const fetcher = vi.fn(async (url: string, init?: RequestInit) => {
    const body = JSON.parse(String(init?.body));
    if (url.endsWith("/resolve")) return Response.json(lookup);
    if (url.endsWith("/orders")) { expect(body).toEqual({ code, amount: 10000 }); return Response.json({ order, status_token: token }); }
    expect(url).toBe("/api/public/recharge/status");
    expect(body).toEqual({ order_no: order.order_no, status_token: token });
    return Response.json({ order: { ...order, status: "credited" } });
  });
  vi.stubGlobal("fetch", fetcher);
  render(<PublicRecharge />);
  fireEvent.change(screen.getByRole("textbox", { name: "充值码" }), { target: { value: code } });
  await act(async () => { fireEvent.click(screen.getByRole("button", { name: "核对充值码" })); });
  expect(screen.queryByText("a***")).not.toBeInTheDocument();
  expect(screen.getByRole("textbox", { name: "充值码" })).toHaveValue(code);
  expect(screen.queryByRole("textbox", { name: /邮箱/ })).not.toBeInTheDocument();
  await act(async () => { fireEvent.click(screen.getByRole("button", { name: "生成付款码" })); });
  expect(screen.getByTitle("付款二维码")).toBeInTheDocument();
  expect(JSON.parse(sessionStorage.getItem(`una-recharge:${code}`)!).token).toBe(token);
  await act(async () => { await vi.advanceTimersByTimeAsync(5000); });
  expect(screen.getAllByText("充值已到账").length).toBeGreaterThan(0);
  expect(fetcher.mock.calls.every(([url]) => String(url).startsWith("/api/public/recharge/"))).toBe(true);
});

it("restores existing payment and polls after share code is disabled, while new orders remain blocked", async () => {
  vi.useFakeTimers();
  sessionStorage.setItem(`una-recharge:${code}`, JSON.stringify({ order, token }));
  let reads = 0;
  const fetcher = vi.fn(async (url: string) => {
    if (url.endsWith("/resolve")) return Response.json({ code: "CODE_UNAVAILABLE" }, { status: 404 });
    reads++;
    return Response.json({ order: { ...order, status: reads === 1 ? "pending" : "credited" } });
  });
  vi.stubGlobal("fetch", fetcher);
  await act(async () => { render(<PublicRecharge initialCode={code} />); });
  expect(screen.getByTitle("付款二维码")).toBeInTheDocument();
  expect(fetcher.mock.calls.some(([url]) => url.endsWith("/status"))).toBe(true);
  await act(async () => { await vi.advanceTimersByTimeAsync(5000); });
  expect(screen.getAllByText("充值已到账").length).toBeGreaterThan(0);
  expect(fetcher.mock.calls.some(([url]) => url.endsWith("/orders"))).toBe(false);
});

it("shows owner share QR, copies code/link and requires explicit rotation/disable confirmation", async () => {
  const owner = { code: "7K2M9Q4XB3TD", status: "active", created_at: "2026-10-25T01:00:00Z" };
  const fetcher = vi.fn(async (url: string, init?: RequestInit) => {
    if (url.endsWith("/records")) return Response.json({ records: [{ amount: 100, credited_at: owner.created_at, reference: "6789", status: "credited" }] });
    if (init?.method === "POST") return Response.json({ code: JSON.parse(String(init.body)).action === "disable" ? null : { ...owner, code: "0123456789AB" } });
    return Response.json({ code: owner });
  });
  vi.stubGlobal("fetch", fetcher);
  const confirm = vi.spyOn(window, "confirm").mockReturnValue(false);
  render(<RechargeCodePanel />);
  await waitFor(() => expect(screen.getByText(code)).toBeInTheDocument());
  expect(await screen.findByTitle("充值码分享链接二维码")).toBeInTheDocument();
  expect(screen.getByText("已到账")).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "复制充值码" }));
  await waitFor(() => expect(copyText).toHaveBeenNthCalledWith(1, code));
  fireEvent.click(screen.getByRole("button", { name: "复制链接" }));
  await waitFor(() => expect(copyText).toHaveBeenNthCalledWith(2, `${window.location.origin}/r/${code}`));
  fireEvent.click(screen.getByRole("button", { name: "重新生成" }));
  expect(fetcher.mock.calls.some(([, init]) => init?.method === "POST")).toBe(false);
  confirm.mockReturnValue(true);
  fireEvent.click(screen.getByRole("button", { name: "重新生成" }));
  await waitFor(() => expect(screen.getByText("UNA-0123-4567-89AB")).toBeInTheDocument());
  fireEvent.click(screen.getByRole("button", { name: "停用" }));
  await waitFor(() => expect(screen.getByRole("button", { name: "生成充值码" })).toBeInTheDocument());
});


it("restores manually entered code from /r after reload even if disabled", async () => {
  vi.useFakeTimers();
  sessionStorage.setItem("una-recharge:active-code", code);
  sessionStorage.setItem(`una-recharge:${code}`, JSON.stringify({ order, token }));
  let reads = 0;
  vi.stubGlobal("fetch", vi.fn(async (url: string) => {
    if (url.endsWith("/resolve")) return Response.json({}, { status: 404 });
    reads++;
    return Response.json({ order: { ...order, status: reads === 1 ? "pending" : "credited" } });
  }));
  await act(async () => { render(<PublicRecharge />); });
  expect(screen.getByRole("textbox", { name: "充值码" })).toHaveValue(code);
  expect(screen.getByTitle("付款二维码")).toBeInTheDocument();
  await act(async () => { await vi.advanceTimersByTimeAsync(5000); });
  expect(screen.getAllByText("充值已到账").length).toBeGreaterThan(0);
});

it.each(["malformed response", "credited race"])("keeps old order credential during replacement: %s", async mode => {
  vi.useFakeTimers();
  let generation = 0, statusCalls = 0;
  let finish!: (response: Response) => void;
  const fetcher = vi.fn(async (url: string, init?: RequestInit) => {
    if (url.endsWith("/resolve")) return Response.json(lookup);
    if (url.endsWith("/status")) {
      expect(JSON.parse(String(init?.body))).toEqual({ order_no: order.order_no, status_token: token });
      statusCalls++;
      return Response.json({ order: { ...order, status: mode === "credited race" && statusCalls > 1 ? "credited" : "pending" } });
    }
    if (++generation === 1) return Response.json({ order, status_token: token });
    if (mode === "credited race") return new Promise<Response>(resolve => { finish = resolve; });
    return Response.json({ order: { ...order, order_no: "M2234567890123456789", amount: 10100 }, status_token: "b".repeat(64) });
  });
  vi.stubGlobal("fetch", fetcher);
  await act(async () => { render(<RechargeForm publicCode={code} />); });
  await act(async () => { fireEvent.click(screen.getByRole("button", { name: "生成付款码" })); });
  fireEvent.click(screen.getByRole("checkbox", { name: "我确认尚未付款" }));
  await act(async () => { fireEvent.click(screen.getByRole("button", { name: "重新生成付款码" })); });
  await act(async () => { await vi.advanceTimersByTimeAsync(5000); });
  if (mode === "credited race") await act(async () => { finish(Response.json({ order: { ...order, order_no: "M2234567890123456789" }, status_token: "b".repeat(64) })); });
  const saved = JSON.parse(sessionStorage.getItem(`una-recharge:${code}`)!);
  expect(saved.token).toBe(token);
  expect(saved.order.order_no).toBe(order.order_no);
  expect(saved.order.status).toBe(mode === "credited race" ? "credited" : "pending");
});

it("keeps linked checkout minimal with shared brand and no code-entry or recipient copy", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => Response.json(lookup)));
  await act(async () => { render(<PublicRecharge initialCode={code} />); });
  expect(screen.getByRole("img", { name: "UnaAPI" })).toBeInTheDocument();
  expect(screen.getByRole("heading", { name: "为收款账户充值" })).toBeInTheDocument();
  expect(screen.queryByRole("textbox", { name: "充值码" })).not.toBeInTheDocument();
  expect(screen.queryByText(/无需登录|收款账户：|已创建的付款码/)).not.toBeInTheDocument();
  expect(screen.getByRole("link", { name: "《UnaAPI 充值服务协议》" })).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "生成付款码" })).toBeEnabled();
});
