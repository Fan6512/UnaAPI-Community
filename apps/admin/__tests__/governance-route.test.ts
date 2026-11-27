// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { NextRequest } from "next/server";
import { GET as listRisk } from "@/app/api/risk/route";
import { POST as actRisk } from "@/app/api/risk/[event]/action/route";
import { POST as retryTask } from "@/app/api/tasks/[task]/retry/route";
import { GET as listAudit } from "@/app/api/audit/route";
import { POST as createAdmin } from "@/app/api/settings/admins/route";
const id = "11111111111111111111111111111111";
function req(url: string, method = "GET", body?: unknown) {
  return new NextRequest(url, {
    method,
    headers: {
      origin: "http://admin.local",
      cookie: "una_admin_access=admin-token",
      ...(body ? { "content-type": "application/json" } : {}),
    },
    body: body ? JSON.stringify(body) : undefined,
  });
}
describe("admin governance BFF", () => {
  beforeEach(() => {
    process.env.ADMIN_ORIGIN = "http://admin.local";
    vi.stubGlobal(
      "fetch",
      vi
        .fn()
        .mockResolvedValue(
          new Response(JSON.stringify({ data: [] }), {
            status: 200,
            headers: { "content-type": "application/json" },
          }),
        ),
    );
  });
  afterEach(() => {
    vi.unstubAllGlobals();
    delete process.env.ADMIN_ORIGIN;
  });
  it("forwards bounded risk filters", async () => {
    await listRisk(
      req(
        "http://admin.local/admin/api/risk?status=open&risk_level=high&payload=secret",
      ),
    );
    expect(vi.mocked(fetch).mock.calls[0][0]).toBe(
      "http://127.0.0.1:8081/api/v1/admin/risk/events?status=open&risk_level=high",
    );
  });
  it("maps risk actions to the single explicit command endpoint", async () => {
    const response = await actRisk(
      req("http://admin.local/admin/api/risk/9/action", "POST", {
        expected_version: 2,
        action: "resolve",
        reason: "人工复核",
        resolution: { decision: "allow" },
      }),
      { params: Promise.resolve({ event: "9" }) },
    );
    expect(response.status).toBe(200);
    const [url, init] = vi.mocked(fetch).mock.calls[0];
    expect(url).toBe("http://127.0.0.1:8081/api/v1/admin/risk/events/action");
    expect(JSON.parse(String(init?.body))).toMatchObject({
      id: 9,
      expected_version: 2,
      action: "resolve",
    });
  });
  it("only retries valid persisted task IDs", async () => {
    await retryTask(
      req(`http://admin.local/admin/api/tasks/${id}/retry`, "POST", {
        reason: "人工重试",
      }),
      { params: Promise.resolve({ task: id }) },
    );
    expect(vi.mocked(fetch).mock.calls[0][0]).toBe(
      "http://127.0.0.1:8081/api/v1/admin/tasks/retry",
    );
  });
  it("drops unknown audit query keys", async () => {
    await listAudit(
      req("http://admin.local/admin/api/audit?outcome=failed&delete=true"),
    );
    expect(vi.mocked(fetch).mock.calls[0][0]).toBe(
      "http://127.0.0.1:8081/api/v1/admin/audit?outcome=failed",
    );
  });
  it("rejects weak administrator passwords before forwarding", async () => {
    const response = await createAdmin(
      req("http://admin.local/admin/api/settings/admins", "POST", {
        email: "ops@una.test",
        password: "short",
        role: "viewer",
        reason: "新增运营",
      }),
    );
    expect(response.status).toBe(400);
    expect(fetch).not.toHaveBeenCalled();
  });
  it.each(["viewer", "admin"])("forwards the current %s role when creating accounts", async (role) => {
    const response = await createAdmin(req("http://admin.local/admin/api/settings/admins", "POST", {
      email: "ops@una.test", password: "TestOnlyPassword123", role, reason: "测试账号",
    }));
    expect(response.status).toBe(200);
    expect(JSON.parse(String(vi.mocked(fetch).mock.calls[0][1]?.body)).role).toBe(role);
  });
  it("rejects the retired operator role before forwarding", async () => {
    const response = await createAdmin(req("http://admin.local/admin/api/settings/admins", "POST", {
      email: "ops@una.test", password: "TestOnlyPassword123", role: "operator", reason: "测试账号",
    }));
    expect(response.status).toBe(400);
    expect(fetch).not.toHaveBeenCalled();
  });
});
