import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { ModelsClient, PricingEditor } from "@/components/models/models-client";
import type { AdminPricing } from "@/lib/model-types";
vi.mock("@/components/step-up-dialog", () => ({ StepUpDialog: ({ onVerified }: { onVerified: () => void }) => <button type="button" onClick={onVerified}>测试验证</button> }));
beforeEach(() => { vi.stubGlobal("fetch", vi.fn(async (input: string | URL | Request) => new Response(JSON.stringify({ data: String(input).includes("ingest-status") ? { initialized: false } : { items: [], page: 1, page_size: 20, total: 0 } })))); });
afterEach(() => { cleanup(); vi.unstubAllGlobals(); });
describe("model management entry", () => {
  it("opens model-only form and does not require a new channel Key", () => {
    render(<ModelsClient role="admin" />);
    expect(screen.getAllByRole("button", { name: "＋ 添加模型" })).toHaveLength(1);
    expect(screen.queryByRole("button", { name: "创建并发布模型" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "＋ 添加模型" }));
    const dialog = screen.getByRole("dialog", { name: "添加模型" });
    expect(within(dialog).getByLabelText("选择已有渠道")).toBeInTheDocument();
    expect(within(dialog).queryByLabelText("API Key")).toBeNull();
    expect(vi.mocked(fetch).mock.calls.some(([, init]) => init?.method === "POST")).toBe(false);
  });
  it("keeps publication unavailable for viewers", async () => {
    render(<ModelsClient role="viewer" />);
    await waitFor(() => expect(screen.getByRole("button", { name: "刷新" })).not.toBeDisabled());
    expect(screen.queryByRole("button", { name: "＋ 添加模型" })).toBeNull();
  });
  it("finds matching types across catalog pages", async () => {
    vi.mocked(fetch).mockImplementation(async input => {
      const url = new URL(String(input), "http://localhost");
      if (url.pathname.endsWith("/ingest-status")) return new Response(JSON.stringify({ data: { initialized: false } }));
      const page = Number(url.searchParams.get("page"));
      const widePage = url.searchParams.get("page_size") === "100";
      const model = page === 2 ? { id: "video", type: "video", display_name: "第二页视频" } : { id: "text", type: "text", display_name: "第一页文本" };
      return new Response(JSON.stringify({ data: { items: [{ ...model, status: "active", v1_status: "enabled", pricing_unit: "per_request" }], page, page_size: widePage ? 100 : 20, total: 101 } }));
    });
    render(<ModelsClient role="viewer" />);
    await screen.findByText("第一页文本");
    fireEvent.change(screen.getByLabelText("模型类型"), { target: { value: "video" } });
    expect(await screen.findByText("第二页视频")).toBeInTheDocument();
    expect(screen.queryByText("第一页文本")).toBeNull();
    expect(screen.getByText("第 1 页 / 共 1 页")).toBeInTheDocument();
  });
  it("retains expected price revision without creating another mapping", async () => {
    const model = { model: "known", display_name: "已发布模型", provider: "synthetic", type: "text", pricing_unit: "per_token", input_price: "2", output_price: "4", cost_input_price: "1", cost_output_price: "2", cache_hit_ratio: "1.0000", cost_cache_hit_ratio: "1.0000", status: "active", revision: 9 } as AdminPricing;
    const onSaved = vi.fn();
    render(<PricingEditor role="admin" open target={model} onOpenChange={vi.fn()} onSaved={onSaved} />);
    expect(screen.queryByLabelText("受管渠道")).toBeNull();
    fireEvent.change(screen.getByLabelText("变更原因"), { target: { value: "修订人民币售价" } });
    fireEvent.change(screen.getByLabelText("输入售价"), { target: { value: "3" } });
    fireEvent.submit(document.querySelector("form")!);
    expect(fetch).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "测试验证" }));
    vi.mocked(fetch).mockResolvedValueOnce(new Response(JSON.stringify({ data: { model: "known" } })));
    fireEvent.submit(document.querySelector("form")!);
    await waitFor(() => expect(onSaved).toHaveBeenCalledWith("价格修订已保存。"));
    const [url, init] = vi.mocked(fetch).mock.calls[0];
    expect(url).toBe("/admin/api/models/known"); expect(init?.method).toBe("PATCH");
    expect(JSON.parse(String(init?.body))).toMatchObject({ expected_revision: 9, input_price: "3", output_price: "4", cost_input_price: "1" });
    expect(JSON.parse(String(init?.body))).not.toHaveProperty("channel_id");
  });
});
