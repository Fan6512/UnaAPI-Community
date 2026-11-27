import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MappingsDialog } from "@/components/channels/mappings-dialog";
import type { AdminChannel } from "@/lib/channel-types";
const channel = { id: "a".repeat(32), name: "移动", provider: "cmcc", adapter_type: "openai-compatible", base_url: "https://api.example.com", region: "cn", settings: {}, default_priority: 17, default_weight: 3, status: "active", desired_version: 5, created_at: "", updated_at: "", mapping_count: 0, outbox: { status: "", attempts: 0, dead_lettered: false } } satisfies AdminChannel;
afterEach(() => { cleanup(); vi.unstubAllGlobals(); });
describe("channel entry", () => {
  it("preselects current independent Key in shared single/batch flow", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({ data: [] }))));
    render(<MappingsDialog target={channel} role="admin" onOpenChange={vi.fn()} onChanged={vi.fn()} />);
    expect(screen.queryByRole("button", { name: "创建并发布模型" })).toBeNull();
    expect(screen.queryByRole("button", { name: "新增映射" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "添加模型" }));
    const dialog = screen.getByRole("dialog", { name: "添加模型" });
    expect(within(dialog).getByText(/当前渠道：/)).toBeInTheDocument();
    expect(within(dialog).getByLabelText(/移动 的模型 ID/)).toBeInTheDocument();
    expect(within(dialog).getByLabelText(/移动 Priority/)).toHaveValue("17");
    expect(within(dialog).getByLabelText(/移动 Weight/)).toHaveValue("3");
    await waitFor(() => expect(fetch).toHaveBeenCalledTimes(2));
    expect(vi.mocked(fetch).mock.calls.every(([, init]) => !init?.method || init.method === "GET")).toBe(true);
  });
});
