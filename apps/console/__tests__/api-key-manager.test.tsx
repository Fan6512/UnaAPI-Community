import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { APIKeyManager } from "@/components/api-key-manager";
import type { APIKeyItem } from "@/components/api-key-types";
import { copyText } from "@/lib/copy-text";

const KEY_ID = "a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6";
const CANARY = "sk-una-CanaryCanaryCanaryCanaryCanaryCanaryCanary0";
const FUTURE = new Date(Date.now() + 10 * 60 * 1000).toISOString();
const POLL = { fast: 10, slow: 10 };

function makeItem(overrides: Partial<APIKeyItem> = {}): APIKeyItem {
  return {
    id: KEY_ID,
    name: "生产服务",
    status: "pending",
    delivery_status: "not_ready",
    created_at: "2026-07-15T09:00:00Z",
    updated_at: "2026-07-15T09:00:00Z",
    ...overrides,
  };
}
const pendingItem = makeItem();
const readyItem = makeItem({ status: "active", delivery_status: "ready", delivery_expires_at: FUTURE, key_prefix: "sk-una-Canar", key_suffix: "anary0" });
const consumedItem = makeItem({ status: "active", delivery_status: "consumed", key_prefix: "sk-una-Canar", key_suffix: "anary0" });
const revokingItem = makeItem({ status: "revocation_pending", delivery_status: "expired" });
const revokedItem = makeItem({ status: "revoked", delivery_status: "expired", revoked_at: "2026-07-15T09:30:00Z" });

function jsonResponse(status: number, body: unknown) {
  return new Response(JSON.stringify(body), { status, headers: { "content-type": "application/json" } });
}

type FetchCall = { url: string; method: string };
const calls: FetchCall[] = [];
function countCalls(url: string, method: string) {
  return calls.filter((call) => call.url === url && call.method === method).length;
}

function mockFetchRoutes(routes: (call: FetchCall, index: number) => Response | Promise<Response>) {
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const call = { url: String(input), method: init?.method ?? "GET" };
    calls.push(call);
    return routes(call, calls.length - 1);
  }));
}

beforeEach(() => {
  calls.length = 0;
  localStorage.clear();
  sessionStorage.clear();
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("copy compatibility", () => {
  it("falls back to execCommand for the HTTP preview origin", async () => {
    Object.defineProperty(navigator, "clipboard", { configurable: true, value: undefined });
    const execCommand = vi.fn(() => true);
    Object.defineProperty(document, "execCommand", { configurable: true, value: execCommand });
    try {
      await copyText(CANARY);
      expect(execCommand).toHaveBeenCalledWith("copy");
      expect(document.querySelector("textarea")).toBeNull();
    } finally {
      Reflect.deleteProperty(navigator, "clipboard");
      Reflect.deleteProperty(document, "execCommand");
    }
  });
});

describe("create flow", () => {
  it("accepts the 202 create response and shows the issuing state without expecting a raw key", async () => {
    let statusCalls = 0;
    mockFetchRoutes((call) => {
      if (call.url === "/api/keys" && call.method === "POST") {
        return jsonResponse(202, { api_key_id: KEY_ID, operation_id: "b".repeat(32), status: "pending", status_url: `/api/v1/api-keys/${KEY_ID}` });
      }
      if (call.url === `/api/keys/${KEY_ID}` && call.method === "GET") {
        statusCalls += 1;
        if (statusCalls < 2) return jsonResponse(200, { api_key: pendingItem, operation_status: "provisioning" });
        return jsonResponse(200, { api_key: readyItem, operation_status: "active" });
      }
      throw new Error("unexpected " + call.method + " " + call.url);
    });
    const user = userEvent.setup();
    render(<APIKeyManager initialKeys={[]} pollIntervals={POLL} />);
    await user.type(screen.getByLabelText("密钥名称"), "生产服务");
    await user.click(screen.getByRole("button", { name: "创建密钥" }));
    expect(await screen.findByText("签发中")).toBeInTheDocument();
    expect(document.body.textContent).not.toContain(CANARY);
    expect(await screen.findByRole("button", { name: "查看并复制密钥" })).toBeInTheDocument();
  });
});

describe("polling", () => {
  it("stops polling once the key reaches a terminal claimable state", async () => {
    let statusCalls = 0;
    mockFetchRoutes(() => {
      statusCalls += 1;
      return jsonResponse(200, { api_key: readyItem, operation_status: "active" });
    });
    render(<APIKeyManager initialKeys={[pendingItem]} pollIntervals={POLL} />);
    expect(await screen.findByRole("button", { name: "查看并复制密钥" })).toBeInTheDocument();
    const settled = statusCalls;
    await new Promise((resolve) => setTimeout(resolve, 120));
    expect(statusCalls).toBe(settled);
  });

  it("stops polling after unmount", async () => {
    mockFetchRoutes(() => jsonResponse(200, { api_key: pendingItem, operation_status: "provisioning" }));
    const { unmount } = render(<APIKeyManager initialKeys={[pendingItem]} pollIntervals={POLL} />);
    await waitFor(() => expect(calls.length).toBeGreaterThan(0));
    unmount();
    const settled = calls.length;
    await new Promise((resolve) => setTimeout(resolve, 120));
    expect(calls.length).toBe(settled);
  });

  it("pauses after repeated poll failures and resumes via the retry button", async () => {
    let failing = true;
    mockFetchRoutes(() => {
      if (failing) return jsonResponse(503, { code: "BUSINESS_API_UNAVAILABLE", message: "不可用" });
      return jsonResponse(200, { api_key: readyItem, operation_status: "active" });
    });
    const user = userEvent.setup();
    render(<APIKeyManager initialKeys={[pendingItem]} pollIntervals={POLL} />);
    const retry = await screen.findByRole("button", { name: "重试查询" });
    const paused = calls.length;
    await new Promise((resolve) => setTimeout(resolve, 80));
    expect(calls.length).toBe(paused);
    failing = false;
    await user.click(retry);
    expect(await screen.findByRole("button", { name: "查看并复制密钥" })).toBeInTheDocument();
  });
});

describe("one-time consume", () => {
  it("shows the raw key exactly once, clears it on close, and never persists it", async () => {
    mockFetchRoutes((call) => {
      if (call.url === `/api/keys/${KEY_ID}/consume` && call.method === "POST") {
        return jsonResponse(200, { key: CANARY });
      }
      throw new Error("unexpected " + call.method + " " + call.url);
    });
    const user = userEvent.setup();
    render(<APIKeyManager initialKeys={[readyItem]} pollIntervals={POLL} />);
    await user.click(screen.getByRole("button", { name: "查看并复制密钥" }));
    const dialog = await screen.findByRole("dialog");
    expect(dialog.textContent).toContain(CANARY);
    expect(dialog.textContent).toContain("无法恢复或再次显示");
    expect(localStorage.length).toBe(0);
    expect(sessionStorage.length).toBe(0);
    expect(document.cookie).not.toContain(CANARY);
    expect(window.location.href).not.toContain(CANARY);
    await user.click(screen.getByRole("button", { name: "我已安全保存" }));
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(document.body.textContent).not.toContain(CANARY);
    expect(screen.queryByRole("button", { name: "查看并复制密钥" })).toBeNull();
    expect(screen.getByText("使用中")).toBeInTheDocument();
    expect(countCalls(`/api/keys/${KEY_ID}/consume`, "POST")).toBe(1);
    // 触发按钮领取后已卸载，焦点应回退到对应密钥卡片而不是落到 body。
    expect(document.activeElement).not.toBe(document.body);
    expect(document.activeElement).toBe(document.querySelector(`[data-key-card="${KEY_ID}"]`));
  });

  it("clears the secret when the dialog is closed with Escape", async () => {
    mockFetchRoutes(() => jsonResponse(200, { key: CANARY }));
    const user = userEvent.setup();
    render(<APIKeyManager initialKeys={[readyItem]} pollIntervals={POLL} />);
    await user.click(screen.getByRole("button", { name: "查看并复制密钥" }));
    await screen.findByRole("dialog");
    fireEvent.keyDown(document, { key: "Escape" });
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(document.body.textContent).not.toContain(CANARY);
    expect(document.activeElement).not.toBe(document.body);
    expect(document.activeElement).toBe(document.querySelector(`[data-key-card="${KEY_ID}"]`));
  });

  it("traps Tab focus inside the dialog in both directions", async () => {
    mockFetchRoutes(() => jsonResponse(200, { key: CANARY }));
    const user = userEvent.setup();
    render(<APIKeyManager initialKeys={[readyItem]} pollIntervals={POLL} />);
    await user.click(screen.getByRole("button", { name: "查看并复制密钥" }));
    const dialog = await screen.findByRole("dialog");
    const copyButton = screen.getByRole("button", { name: "复制" });
    const closeButton = screen.getByRole("button", { name: "我已安全保存" });
    expect(document.activeElement).toBe(dialog);

    closeButton.focus();
    fireEvent.keyDown(document, { key: "Tab" });
    expect(document.activeElement).toBe(copyButton);

    copyButton.focus();
    fireEvent.keyDown(document, { key: "Tab", shiftKey: true });
    expect(document.activeElement).toBe(closeButton);

    document.body.focus();
    fireEvent.keyDown(document, { key: "Tab" });
    expect(dialog.contains(document.activeElement)).toBe(true);
  });

  it("does not retain the secret across a fresh mount (refresh equivalent)", async () => {
    mockFetchRoutes(() => jsonResponse(200, { key: CANARY }));
    const user = userEvent.setup();
    const { unmount } = render(<APIKeyManager initialKeys={[readyItem]} pollIntervals={POLL} />);
    await user.click(screen.getByRole("button", { name: "查看并复制密钥" }));
    await screen.findByRole("dialog");
    unmount();
    render(<APIKeyManager initialKeys={[consumedItem]} pollIntervals={POLL} />);
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(document.body.textContent).not.toContain(CANARY);
    expect(localStorage.length).toBe(0);
    expect(sessionStorage.length).toBe(0);
  });

  it("handles 202 recovery without repeating consume automatically", async () => {
    mockFetchRoutes((call) => {
      if (call.url === `/api/keys/${KEY_ID}/consume`) return jsonResponse(202, { code: "SECRET_RECOVERY_PENDING", message: "恢复中" });
      throw new Error("unexpected " + call.method + " " + call.url);
    });
    const user = userEvent.setup();
    render(<APIKeyManager initialKeys={[readyItem]} pollIntervals={POLL} />);
    await user.click(screen.getByRole("button", { name: "查看并复制密钥" }));
    expect(await screen.findByText(/正在恢复/)).toBeInTheDocument();
    await new Promise((resolve) => setTimeout(resolve, 80));
    expect(countCalls(`/api/keys/${KEY_ID}/consume`, "POST")).toBe(1);
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("handles duplicate consume conflicts by refreshing server state", async () => {
    mockFetchRoutes((call) => {
      if (call.url === `/api/keys/${KEY_ID}/consume`) return jsonResponse(409, { code: "API_KEY_CONFLICT", message: "当前状态不允许该操作" });
      if (call.url === `/api/keys/${KEY_ID}` && call.method === "GET") return jsonResponse(200, { api_key: consumedItem, operation_status: "active" });
      throw new Error("unexpected " + call.method + " " + call.url);
    });
    const user = userEvent.setup();
    render(<APIKeyManager initialKeys={[readyItem]} pollIntervals={POLL} />);
    await user.click(screen.getByRole("button", { name: "查看并复制密钥" }));
    expect(await screen.findByText(/已被领取|不允许领取/)).toBeInTheDocument();
    expect(await screen.findByText("使用中")).toBeInTheDocument();
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("handles expired delivery with revoke-and-recreate guidance", async () => {
    mockFetchRoutes(() => jsonResponse(410, { code: "SECRET_DELIVERY_EXPIRED", message: "已过期" }));
    const user = userEvent.setup();
    render(<APIKeyManager initialKeys={[readyItem]} pollIntervals={POLL} />);
    await user.click(screen.getByRole("button", { name: "查看并复制密钥" }));
    expect(await screen.findByText(/领取窗口已过期/)).toBeInTheDocument();
    expect(await screen.findByText("领取已过期")).toBeInTheDocument();
    expect(screen.queryByRole("dialog")).toBeNull();
  });
});

describe("delivery deadline", () => {
  it("flips claimable to expired automatically when the deadline passes without user action", async () => {
    mockFetchRoutes((call) => {
      throw new Error("unexpected " + call.method + " " + call.url);
    });
    const soonExpiring = makeItem({ status: "active", delivery_status: "ready", delivery_expires_at: new Date(Date.now() + 60).toISOString(), key_prefix: "sk-una-Canar", key_suffix: "anary0" });
    render(<APIKeyManager initialKeys={[soonExpiring]} pollIntervals={POLL} />);
    expect(screen.getByRole("button", { name: "查看并复制密钥" })).toBeInTheDocument();
    await waitFor(() => expect(screen.queryByRole("button", { name: "查看并复制密钥" })).toBeNull());
    expect(screen.getByText("领取已过期")).toBeInTheDocument();
    expect(countCalls(`/api/keys/${KEY_ID}/consume`, "POST")).toBe(0);
  });
});

describe("revoke flow", () => {
  it("shows the asynchronous revoking state and settles to revoked via polling", async () => {
    vi.spyOn(window, "confirm").mockReturnValue(true);
    let allowRevoked = false;
    let statusCalls = 0;
    mockFetchRoutes((call) => {
      if (call.method === "DELETE") {
        return jsonResponse(202, { api_key: revokingItem, operation_status: "revocation_pending", message: "密钥吊销请求已提交" });
      }
      if (call.method === "GET") {
        statusCalls += 1;
        if (!allowRevoked) return jsonResponse(200, { api_key: revokingItem, operation_status: "revocation_pending" });
        return jsonResponse(200, { api_key: revokedItem, operation_status: "revoked" });
      }
      throw new Error("unexpected " + call.method + " " + call.url);
    });
    const user = userEvent.setup();
    render(<APIKeyManager initialKeys={[readyItem]} pollIntervals={POLL} />);
    await user.click(screen.getByRole("button", { name: "吊销" }));
    expect(await screen.findByText("吊销中", { selector: ".status-pill" })).toBeInTheDocument();
    allowRevoked = true;
    expect(await screen.findByText("已吊销", { selector: ".status-pill" })).toBeInTheDocument();
    const settled = statusCalls;
    await new Promise((resolve) => setTimeout(resolve, 80));
    expect(statusCalls).toBe(settled);
  });
});

describe("session handling", () => {
  it("redirects to the session refresher when create hits 401", async () => {
    const assign = vi.fn();
    const original = window.location;
    Object.defineProperty(window, "location", { value: { ...original, assign }, writable: true });
    mockFetchRoutes(() => jsonResponse(401, { code: "INVALID_TOKEN", message: "登录已过期" }));
    const user = userEvent.setup();
    render(<APIKeyManager initialKeys={[]} pollIntervals={POLL} />);
    await user.type(screen.getByLabelText("密钥名称"), "x");
    await user.click(screen.getByRole("button", { name: "创建密钥" }));
    await waitFor(() => expect(assign).toHaveBeenCalledWith("/api/auth/session?return=/console/keys"));
    Object.defineProperty(window, "location", { value: original, writable: true });
  });

  it("surfaces a retryable error when the BFF reports the Business API unavailable", async () => {
    mockFetchRoutes(() => jsonResponse(503, { code: "BUSINESS_API_UNAVAILABLE", message: "密钥服务暂时不可用" }));
    const user = userEvent.setup();
    render(<APIKeyManager initialKeys={[]} pollIntervals={POLL} />);
    await user.type(screen.getByLabelText("密钥名称"), "x");
    await user.click(screen.getByRole("button", { name: "创建密钥" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("密钥服务暂时不可用");
  });

  it("fails closed on an invalid create payload", async () => {
    mockFetchRoutes(() => jsonResponse(202, { unexpected: true }));
    const user = userEvent.setup();
    render(<APIKeyManager initialKeys={[]} pollIntervals={POLL} />);
    await user.type(screen.getByLabelText("密钥名称"), "x");
    await user.click(screen.getByRole("button", { name: "创建密钥" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("密钥创建失败");
  });
});
