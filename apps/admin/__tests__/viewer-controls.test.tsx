import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { RiskClient } from "@/components/governance/risk-client";
import { TasksClient } from "@/components/governance/tasks-client";
import { ChannelRow } from "@/components/channels/channel-row";
import { UserDetail } from "@/components/users/user-detail";
import userEvent from "@testing-library/user-event";
import type { AdminChannel } from "@/lib/channel-types";
import type { ManagedUser } from "@/lib/user-types";

afterEach(() => { cleanup(); vi.unstubAllGlobals(); });
describe("viewer controls", () => {
  it.each(["viewer", "admin"] as const)("shows risk writes only to admin (%s)", async (role) => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(JSON.stringify({ data: [{
      id: 1, event_type: "test-risk", status: "open", risk_level: "high", version: 1, created_at: "2026-10-11T00:00:00Z",
    }] }))));
    render(<RiskClient role={role} />);
    await screen.findByText("test-risk");
    expect(screen.queryByRole("button", { name: "受理" }) !== null).toBe(role === "admin");
    expect(screen.queryByRole("textbox", { name: "处置原因" }) !== null).toBe(role === "admin");
  });
  it.each(["viewer", "admin"] as const)("shows task retry only to admin (%s)", async (role) => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(JSON.stringify({ data: [{
      id: "1".repeat(32), event_type: "test-task", status: "dead_letter", can_retry: true, attempts: 1,
    }] }))));
    render(<TasksClient role={role} />);
    await screen.findByText("test-task");
    expect(screen.queryByRole("button", { name: "重试" }) !== null).toBe(role === "admin");
  });
  it.each(["viewer", "admin"] as const)("shows channel checks only to admin (%s)", (role) => {
    const item: AdminChannel = {
      id: "1".repeat(32), name: "测试渠道", provider: "test", adapter_type: "openai", base_url: "https://example.com", region: "test",
      settings: {}, default_priority: 1, default_weight: 1, status: "active", desired_version: 1,
      created_at: "2026-10-11T00:00:00Z", updated_at: "2026-10-11T00:00:00Z", mapping_count: 0,
      outbox: { status: "dead_letter", attempts: 3, dead_lettered: true },
    };
    const rotate = vi.fn();
    render(<table><tbody><ChannelRow item={item} role={role} testing={false} onTest={vi.fn()} onEdit={vi.fn()} onMappings={vi.fn()} onCredential={rotate} /></tbody></table>);
    expect(screen.queryByRole("button", { name: "检查连接" }) !== null).toBe(role === "admin");
    expect(screen.getByRole("button", { name: "管理模型" })).toBeInTheDocument();
    expect(screen.getByText("已启用")).toBeInTheDocument();
    expect(screen.getByText("同步失败")).toBeInTheDocument();
    expect(screen.getByText("尚未检查")).not.toHaveClass("test-result");
    const menu = screen.getByText("更多").closest("details")!;
    menu.open = true;
    const rotateButton = screen.queryByRole("button", { name: "更换 API Key" });
    expect(rotateButton !== null).toBe(role === "admin");
    rotateButton?.click();
    expect(rotate).toHaveBeenCalledTimes(role === "admin" ? 1 : 0);
  });
  it("keeps user account and API Key management read-only for viewers", async () => {
    const target: ManagedUser = {
      id: "1".repeat(32), email: "test@example.com", role: "user", status: "active", provisioning_status: "ready",
      token_version: 1, gateway_state_version: 1, created_at: "2026-10-11T00:00:00Z",
    };
    vi.stubGlobal("fetch", vi.fn(async (url: string) => {
      const data = url.includes("/keys") ? [{ id: "2".repeat(32), name: "test-key", status: "active", delivery_status: "ready" }]
        : url.includes("/transactions") ? { transactions: [] }
        : url.includes("/wallet") ? { balance: "1.0000" }
        : url.includes("/security-events") ? [] : target;
      return new Response(JSON.stringify({ data }));
    }));
    render(<UserDetail target={target} role="viewer" onClose={vi.fn()} onChanged={vi.fn()} />);
    await screen.findByText("active");
    expect(screen.queryByRole("button", { name: "保存状态" })).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "API Key" }));
    await screen.findByText("test-key");
    expect(screen.queryByRole("button", { name: "禁用 Key" })).toBeNull();
    expect(vi.mocked(fetch).mock.calls.every(([, init]) => !init || !init.method || init.method === "GET")).toBe(true);
  });
});
