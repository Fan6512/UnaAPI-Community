import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { ChannelEditor } from "@/components/channels/channel-editor";
import type { AdminChannel } from "@/lib/channel-types";

vi.mock("@/components/step-up-dialog", () => ({ StepUpDialog: ({ onVerified }: { onVerified: () => void }) => <button type="button" onClick={onVerified}>测试验证</button> }));
afterEach(() => { cleanup(); vi.unstubAllGlobals(); });
const channel = {
  id: "a".repeat(32), name: "移动", provider: "cmcc", adapter_type: "openai-compatible", base_url: "https://api.example.com", region: "cn",
  settings: { group: "custom", preserved: true }, default_priority: 17, default_weight: 3, status: "active", desired_version: 5,
  created_at: "", updated_at: "", mapping_count: 0, outbox: { status: "", attempts: 0, dead_lettered: false },
} satisfies AdminChannel;
describe("channel editor compatibility", () => {
  it("keeps advanced settings and optimistic version when the section stays closed", async () => {
    const fetcher = vi.fn().mockResolvedValue(new Response(JSON.stringify({ data: {} })));
    vi.stubGlobal("fetch", fetcher);
    render(<ChannelEditor target={channel} onOpenChange={vi.fn()} onSaved={vi.fn()} />);
    expect(document.querySelector("details")?.open).toBe(false);
    fireEvent.change(screen.getByLabelText("变更原因"), { target: { value: "修改名称" } });
    fireEvent.click(screen.getByRole("button", { name: "测试验证" }));
    fireEvent.submit(document.querySelector("form")!);
    await waitFor(() => expect(fetcher).toHaveBeenCalledOnce());
    expect(JSON.parse(fetcher.mock.calls[0][1].body)).toMatchObject({ settings: channel.settings, default_priority: 17, default_weight: 3, expected_version: 5 });
    expect(JSON.parse(fetcher.mock.calls[0][1].body)).not.toHaveProperty("credential");
  });
  it("explains a full inference URL without changing or submitting it", async () => {
    vi.stubGlobal("fetch", vi.fn());
    const fullURL = "https://api.example.com/v1/chat/completions";
    render(<ChannelEditor target={{ ...channel, base_url: fullURL }} onOpenChange={vi.fn()} onSaved={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: "测试验证" }));
    fireEvent.submit(document.querySelector("form")!);
    await waitFor(() => expect(screen.getByRole("alert")).toHaveTextContent("API 根地址"));
    expect(screen.getByLabelText("Base URL（API 根地址）")).toHaveValue(fullURL);
    expect(fetch).not.toHaveBeenCalled();
  });
});
