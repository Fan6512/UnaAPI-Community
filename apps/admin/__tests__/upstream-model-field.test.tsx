import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { UpstreamModelField } from "@/components/channels/upstream-model-field";
import { adminErrorMessage } from "@/lib/admin-error";
import { OutboxState } from "@/components/channels/channel-row";

afterEach(() => { cleanup(); vi.unstubAllGlobals(); });
describe("upstream model selection", () => {
  it("does not treat an old completed event as current configuration convergence", () => {
    const value = { status: "completed" as const, attempts: 1, dead_lettered: false };
    const { rerender } = render(<OutboxState value={value} converged={false} />);
    expect(screen.getByText("事件已完成，版本待同步")).toBeInTheDocument();
    rerender(<OutboxState value={value} converged />);
    expect(screen.getByText("已同步")).toBeInTheDocument();
  });
  it("loads only on explicit action and never changes the selected model", async () => {
    const change = vi.fn();
    const fetcher = vi.fn().mockResolvedValue(new Response(JSON.stringify({ data: ["text-a"] })));
    vi.stubGlobal("fetch", fetcher);
    render(<UpstreamModelField channelID="a" value="existing" onChange={change} />);
    expect(fetcher).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "读取上游模型列表" }));
    await waitFor(() => expect(document.querySelector('option[value="text-a"]')).not.toBeNull());
    expect(fetcher.mock.calls[0][0]).toBe("/admin/api/channels/a/models");
    expect(change).not.toHaveBeenCalled();
  });
  it("keeps a manually entered ID editable after optional discovery fails", async () => {
    const change = vi.fn();
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response("unavailable", { status: 503 })));
    render(<UpstreamModelField channelID="a" value="vendor/private-model" onChange={change} />);
    fireEvent.click(screen.getByRole("button", { name: "读取上游模型列表" }));
    await screen.findByRole("alert");
    const input = screen.getByLabelText("上游模型名");
    expect(input).toHaveValue("vendor/private-model");
    expect(input).not.toBeDisabled();
    fireEvent.change(input, { target: { value: "vendor/other" } });
    expect(change).toHaveBeenCalledWith("vendor/other");
    expect(screen.getByText(/读取列表仅为可选辅助/)).toBeInTheDocument();
  });
  it("ignores a late response after switching channels", async () => {
    let resolve!: (response: Response) => void;
    vi.stubGlobal("fetch", vi.fn(() => new Promise<Response>((done) => { resolve = done; })));
    const { rerender } = render(<UpstreamModelField channelID="a" value="" onChange={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: "读取上游模型列表" }));
    rerender(<UpstreamModelField channelID="b" value="" onChange={vi.fn()} />);
    resolve(new Response(JSON.stringify({ data: ["old-channel-model"] })));
    await waitFor(() => expect(screen.getByRole("button")).not.toBeDisabled());
    expect(document.querySelector('option[value="old-channel-model"]')).toBeNull();
  });
  it("explains HTML maintenance errors with a request identifier", () => {
    const response = new Response("maintenance", { status: 503, headers: { "x-request-id": "req-test" } });
    expect(adminErrorMessage(response, null, "保存失败")).toContain("维护");
    expect(adminErrorMessage(response, null, "保存失败")).toContain("req-test");
    expect(adminErrorMessage(new Response(null, { status: 401 }), null, "保存失败")).toContain("重新登录");
    expect(adminErrorMessage(new Response(null, { status: 403 }), { message: "二次认证已过期" }, "保存失败")).toBe("二次认证已过期");
  });
});
