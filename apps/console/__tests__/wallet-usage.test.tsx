import React from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { WalletUsage } from "@/components/wallet-usage";
import type { WalletUsageResponse } from "@/lib/schemas";
const row = { id: "abcdef0123456789", request_id_display: "abcd…6789", model: "sensenova-6.8-flash-lite", created_at: "2026-10-20T05:36:29Z", prompt_tokens: 103, completion_tokens: 1352, cached_prompt_tokens: 0, cost: "0.002910", is_billed: true, charged_amount: "0.0029", status: "success" as const };
afterEach(() => { cleanup(); vi.unstubAllGlobals(); });
describe("own usage", () => {
 it("shows real tokens and exact ledger charge rather than rounding usage cost", () => {
  render(<WalletUsage initialPage={{usage:[row]}} />);
  expect(screen.getByText("103")).toBeTruthy(); expect(screen.getByText("1352")).toBeTruthy();
  expect(screen.getByText("0.0029")).toBeTruthy(); expect(screen.getByText("abcd…6789")).toBeTruthy();
  expect(screen.queryByText("0.002910")).toBeNull();
 });
 it("never presents a failed read as no consumption or null charge as zero", () => {
  const {rerender}=render(<WalletUsage initialPage={{usage:[]}} available={false} />);
  expect(screen.getByRole("alert").textContent).toContain("不代表没有消费");
  rerender(<WalletUsage initialPage={{usage:[{...row,charged_amount:null,is_billed:false}]}} />);
  expect(screen.getByText("待结算")).toBeTruthy();
 });
 it("loads validated pages without repeating rows or exposing raw error payload", async () => {
  const user=userEvent.setup();
  const next:WalletUsageResponse={usage:[row,{...row,id:"fedcba9876543210",request_id_display:"fedc…3210"}]};
  vi.stubGlobal("fetch",vi.fn().mockResolvedValue(new Response(JSON.stringify(next))));
  render(<WalletUsage initialPage={{usage:[row],next_cursor:"bmV4dA"}} />);
  await user.click(screen.getByRole("button",{name:"加载更多用量"}));
  expect(await screen.findByText("fedc…3210")).toBeTruthy(); expect(screen.getAllByText("abcd…6789")).toHaveLength(1);
  expect(fetch).toHaveBeenCalledWith("/api/wallet/usage?limit=20&cursor=bmV4dA",expect.objectContaining({cache:"no-store",credentials:"same-origin"}));
 });
});
