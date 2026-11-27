import { act, cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, describe, expect, it, vi } from "vitest";
import { LoginForm, InitialPasswordForm, MFAVerificationForm } from "@/components/auth-forms";
import { AuditClient } from "@/components/governance/audit-client";
import { LogsClient } from "@/components/logs/logs-client";
import { UserDetail } from "@/components/users/user-detail";
import { AgentsClient } from "@/components/referral/agents-client";
import { WithdrawalsClient } from "@/components/referral/withdrawals-client";

afterEach(() => { cleanup(); vi.unstubAllGlobals(); });

describe("Admin UI audit regressions", () => {
  it("ignores a previous user's late action failure", async () => {
    const a = { id: "11111111111111111111111111111111", email: "a@example.invalid", role: "user" as const, status: "active" as const, provisioning_status: "ready", token_version: 1, gateway_state_version: 1, created_at: "2026-10-11T00:00:00Z" };
    const b = { ...a, id: "22222222222222222222222222222222", email: "b@example.invalid" };
    let resolveOld!: (value: Response) => void;
    vi.stubGlobal("fetch", vi.fn((url: string, options?: RequestInit) => options?.method === "PATCH" ? new Promise<Response>(resolve => { resolveOld = resolve; }) : Promise.resolve(new Response(JSON.stringify({ data: url.endsWith(a.id) ? a : b })))));
    const view = render(<UserDetail target={a} role="admin" onClose={() => {}} onChanged={() => {}} />);
    await screen.findByText(a.id);
    await userEvent.selectOptions(screen.getByRole("combobox", { name: "账户状态" }), "suspended");
    await userEvent.type(screen.getByRole("textbox", { name: "变更原因" }), "测试原因");
    await userEvent.click(screen.getByRole("button", { name: "保存状态" }));
    view.rerender(<UserDetail target={b} role="admin" onClose={() => {}} onChanged={() => {}} />);
    await screen.findByText(b.id);
    await act(async () => { resolveOld(new Response(JSON.stringify({ message: "旧账户操作失败" }), { status: 409 })); });
    expect(screen.queryByText("旧账户操作失败")).not.toBeInTheDocument();
    expect(screen.getByText(b.id)).toBeInTheDocument();
  });
  it("ignores a previous user's late response", async () => {
    const a = { id: "11111111111111111111111111111111", email: "a@example.invalid", role: "user" as const, status: "active" as const, provisioning_status: "ready", token_version: 1, gateway_state_version: 1, created_at: "2026-10-11T00:00:00Z" };
    const b = { ...a, id: "22222222222222222222222222222222", email: "b@example.invalid" };
    let resolveOld!: (value: Response) => void;
    vi.stubGlobal("fetch", vi.fn((url: string) => url.endsWith(a.id) ? new Promise<Response>(resolve => { resolveOld = resolve; }) : Promise.resolve(new Response(JSON.stringify({ data: b })))));
    const view = render(<UserDetail target={a} role="viewer" onClose={() => {}} onChanged={() => {}} />);
    view.rerender(<UserDetail target={b} role="viewer" onClose={() => {}} onChanged={() => {}} />);
    await screen.findByText(b.id);
    await act(async () => { resolveOld(new Response(JSON.stringify({ data: a }))); });
    expect(screen.getByText(b.id)).toBeInTheDocument();
    expect(screen.queryByText(a.id)).not.toBeInTheDocument();
  });

  it("clears an earlier balance when wallet reload fails", async () => {
    const user = { id: "11111111111111111111111111111111", email: "fixture@example.invalid", role: "user" as const, status: "active" as const, provisioning_status: "ready", token_version: 1, gateway_state_version: 1, created_at: "2026-10-11T00:00:00Z" };
    let walletReads = 0;
    vi.stubGlobal("fetch", vi.fn(async (url: string) => {
      if (url.endsWith("/wallet")) { walletReads++; return new Response(JSON.stringify(walletReads === 1 ? { data: { id: "wallet", balance: "5.0000", freeze_balance: "0.0000", version: 1 } } : { message: "钱包读取失败" }), { status: walletReads === 1 ? 200 : 404 }); }
      return new Response(JSON.stringify({ data: url.includes("transactions") ? { transactions: [] } : user }));
    }));
    render(<UserDetail target={user} role="viewer" onClose={() => {}} onChanged={() => {}} />);
    await screen.findByText("业务角色");
    await userEvent.click(screen.getByRole("button", { name: "钱包" }));
    await screen.findByText("¥ 5.0000");
    await userEvent.click(screen.getByRole("button", { name: "账户" }));
    await screen.findByText("业务角色");
    await userEvent.click(screen.getByRole("button", { name: "钱包" }));
    await screen.findByText("钱包读取失败");
    expect(screen.queryByText("¥ 5.0000")).not.toBeInTheDocument();
  });

  it("keeps the account visible when its wallet does not exist", async () => {
    const user = { id: "11111111111111111111111111111111", email: "fixture@example.invalid", role: "user" as const, status: "active" as const, provisioning_status: "ready", token_version: 1, gateway_state_version: 1, created_at: "2026-10-11T00:00:00Z" };
    const request = vi.fn(async (url: string) => new Response(JSON.stringify(url.endsWith("/wallet") ? { code: "WALLET_NOT_FOUND", message: "该账户尚未建立业务钱包" } : { data: url.includes("transactions") ? { transactions: [] } : user }), { status: url.endsWith("/wallet") ? 404 : 200 }));
    vi.stubGlobal("fetch", request);
    render(<UserDetail target={user} role="viewer" onClose={() => {}} onChanged={() => {}} />);
    await screen.findByText("业务角色");
    expect(request).toHaveBeenCalledTimes(1);
    await userEvent.click(screen.getByRole("button", { name: "钱包" }));
    await screen.findByText("该账户尚未建立业务钱包");
    expect(screen.queryByText("¥ 0.0000")).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "账户" }));
    await screen.findByText("业务角色");
  });

  it.each([[AgentsClient, "profiles"], [WithdrawalsClient, "withdrawals"]] as const)("uses current read envelopes and exposes no retired writes (%s)", async (Component, envelope) => {
    vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({ [envelope]: [] }))));
    render(<Component />);
    await screen.findByText(/当前筛选没有/);
    for (const name of ["通过", "拒绝", "标记已打款", "标记代理"]) expect(screen.queryByRole("button", { name })).not.toBeInTheDocument();
  });
  it.each([LoginForm, InitialPasswordForm, MFAVerificationForm])("keeps authentication values out of URLs before hydration (%s)", (Form) => {
    const document = new DOMParser().parseFromString(renderToStaticMarkup(<Form />), "text/html");
    const form = document.querySelector("form");
    expect(form).not.toBeNull();
    expect(form?.method).toBe("post");
  });

  it("shows login failures and lets the user retry without native form navigation", async () => {
    const request = vi.fn().mockResolvedValue(new Response(JSON.stringify({ message: "测试：密码不匹配" }), { status: 401 }));
    vi.stubGlobal("fetch", request);
    render(<LoginForm />);
    await userEvent.type(screen.getByLabelText("管理员邮箱"), "fixture@example.invalid");
    await userEvent.type(screen.getByLabelText("密码"), "FixtureOnly123456");
    await userEvent.click(screen.getByRole("button", { name: "继续安全验证" }));
    await screen.findByText("测试：密码不匹配");
    expect(screen.getByRole("button", { name: "继续安全验证" })).toBeEnabled();
    expect(request).toHaveBeenCalledWith("/admin/api/auth/login", expect.objectContaining({ method: "POST", body: JSON.stringify({ email: "fixture@example.invalid", password: "FixtureOnly123456" }) }));
  });

  it("keeps audit filters identifiable after entering values and reports backend errors", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(JSON.stringify({ message: "测试：审计暂不可用" }), { status: 503 })));
    render(<AuditClient />);
    await screen.findByText("测试：审计暂不可用");
    for (const name of ["操作者 ID", "审计动作", "资源类型"]) expect(screen.getByRole("textbox", { name })).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "审计结果" })).toBeInTheDocument();
  });

  it("renders empty request logs with named filters and switches to the exception queue", async () => {
    const request = vi.fn(async (url: string) => new Response(JSON.stringify({ data: url.includes("operations") ? [] : { items: [], from: "", to: "" } })));
    vi.stubGlobal("fetch", request);
    render(<LogsClient />);
    await screen.findByText("没有符合条件的请求日志");
    for (const name of ["请求 ID / 上游日志 ID", "用户 ID", "API Key ID", "公开模型", "渠道名称"]) expect(screen.getByRole("textbox", { name })).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "请求状态" })).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "请求类型" })).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "异常队列" }));
    await screen.findByText("暂无待处理异常");
    expect(request).toHaveBeenCalledWith("/admin/api/operations?limit=50", expect.anything());
    expect(screen.getByRole("textbox", { name: "请求 ID / 上游日志 ID" })).toBeDisabled();
  });
});
