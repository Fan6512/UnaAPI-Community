import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { WalletOverview } from "@/components/wallet-overview";

vi.mock("next/navigation", () => ({ useRouter: () => ({ refresh: vi.fn() }) }));
afterEach(() => { cleanup(); vi.unstubAllGlobals(); });
const initial = [{ source: "recharge" as const, credited_at: "2026-10-10T00:00:00Z", amount: "20.0000" }];
const props = { wallet: null, transactions: [], rechargeRecords: initial, rechargeCursor: "next_page" };

it("shows both credited recharge types with their exact yuan amounts", () => {
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({ methods: ["scan"] })));
  render(<WalletOverview {...props} rechargeRecords={[initial[0], { ...initial[0], source: "recharge_code", amount: "1.2500" }]} />);
  expect(screen.getByRole("columnheader", { name: "充值类型" })).toBeInTheDocument();
  expect(screen.getByText("普通充值")).toBeInTheDocument();
  expect(screen.getByText("充值码代充")).toBeInTheDocument();
  expect(screen.getByText("¥ 1.2500")).toBeInTheDocument();
});

it("paginates existing records, preserves them on failure, and returns to the previous page", async () => {
  let requests = 0;
  const fetcher = vi.fn(async (url: string) => {
    if (url.endsWith("/methods")) return Response.json({ methods: ["scan"] });
    expect(url).toBe("/api/payments/recharge-records?limit=5&cursor=next_page");
    return ++requests === 1 ? new Response(null, { status: 503 }) : Response.json({ records: [{ ...initial[0], amount: "30.0000" }] });
  });
  vi.stubGlobal("fetch", fetcher);
  render(<WalletOverview {...props} />);
  fireEvent.click(screen.getByRole("button", { name: "下一页" }));
  await screen.findByRole("alert");
  expect(screen.getByText("¥ 20.0000")).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "下一页" }));
  await screen.findByText("¥ 30.0000");
  expect(screen.getByRole("button", { name: "下一页" })).toBeDisabled();
  fireEvent.click(screen.getByRole("button", { name: "上一页" }));
  expect(screen.getByText("¥ 20.0000")).toBeInTheDocument();
});

it("ignores responses from a previously selected tab and resets pagination after refreshed props", async () => {
  let resolve!: (value: Response) => void;
  vi.stubGlobal("fetch", vi.fn(async (url: string) => url.endsWith("/methods") ? Response.json({ methods: ["scan"] }) : new Promise<Response>(done => { resolve = done; })));
  const view = render(<WalletOverview {...props} />);
  fireEvent.click(screen.getByRole("button", { name: "下一页" }));
  fireEvent.click(screen.getByRole("tab", { name: "收支明细" }));
  await act(async () => { resolve(Response.json({ records: [{ ...initial[0], amount: "30.0000" }] })); });
  expect(screen.getByText("暂无收支记录")).toBeInTheDocument();
  fireEvent.click(screen.getByRole("tab", { name: "充值记录" }));
  expect(screen.getByText("¥ 20.0000")).toBeInTheDocument();
  view.rerender(<WalletOverview {...props} rechargeRecords={[{ ...initial[0], amount: "40.0000" }]} />);
  await waitFor(() => expect(screen.getByText("¥ 40.0000")).toBeInTheDocument());
  expect(screen.getByRole("button", { name: "上一页" })).toBeDisabled();
});
