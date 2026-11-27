// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { NextRequest } from "next/server";
import { POST as createKey } from "@/app/api/keys/route";
import { DELETE as revokeKey } from "@/app/api/keys/[id]/route";

const KEY_ID = "a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6";

function makeRequest(url: string, method: "POST" | "DELETE", origin: string | null, body?: unknown) {
  const headers: Record<string, string> = { cookie: "una_access=test-access-token" };
  if (origin !== null) headers.origin = origin;
  // 带 body 就必须带 content-type，跟真实客户端一致（api-key-manager.tsx 的 POST /api/keys
  // 就是这么发的）。少了这个头会被 parseConsoleJSON 挡在 415，测的就不是同源逻辑了。
  if (body !== undefined) headers["content-type"] = "application/json";
  return new NextRequest(url, {
    method,
    headers,
    body: body === undefined ? undefined : JSON.stringify(body),
  });
}
function ctx(id: string = KEY_ID) {
  return { params: Promise.resolve({ id }) };
}

describe("same-origin enforcement on mutating key routes", () => {
  beforeEach(() => {
    vi.stubGlobal("fetch", vi.fn());
  });
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("POST /api/keys rejects missing Origin with 403 and never calls upstream", async () => {
    const response = await createKey(makeRequest("http://console.local/api/keys", "POST", null, { name: "k" }));
    expect(response.status).toBe(403);
    expect((await response.json()).code).toBe("INVALID_ORIGIN");
    expect(fetch).not.toHaveBeenCalled();
  });

  it("POST /api/keys rejects cross-origin with 403 and never calls upstream", async () => {
    const response = await createKey(makeRequest("http://console.local/api/keys", "POST", "http://evil.example", { name: "k" }));
    expect(response.status).toBe(403);
    expect((await response.json()).code).toBe("INVALID_ORIGIN");
    expect(fetch).not.toHaveBeenCalled();
  });

  it("DELETE /api/keys/[id] rejects missing Origin with 403 and never calls upstream", async () => {
    const response = await revokeKey(makeRequest(`http://console.local/api/keys/${KEY_ID}`, "DELETE", null), ctx());
    expect(response.status).toBe(403);
    expect((await response.json()).code).toBe("INVALID_ORIGIN");
    expect(fetch).not.toHaveBeenCalled();
  });

  it("DELETE /api/keys/[id] rejects cross-origin with 403 and never calls upstream", async () => {
    const response = await revokeKey(makeRequest(`http://console.local/api/keys/${KEY_ID}`, "DELETE", "http://evil.example"), ctx());
    expect(response.status).toBe(403);
    expect((await response.json()).code).toBe("INVALID_ORIGIN");
    expect(fetch).not.toHaveBeenCalled();
  });

  it("same-origin requests pass the origin gate and reach upstream", async () => {
    vi.mocked(fetch).mockResolvedValue(new Response(JSON.stringify({ code: "OK" }), { status: 200, headers: { "content-type": "application/json" } }));
    const create = await createKey(makeRequest("http://console.local/api/keys", "POST", "http://console.local", { name: "k" }));
    expect(create.status).not.toBe(403);
    const revoke = await revokeKey(makeRequest(`http://console.local/api/keys/${KEY_ID}`, "DELETE", "http://console.local"), ctx());
    expect(revoke.status).not.toBe(403);
    expect(fetch).toHaveBeenCalledTimes(2);
  });
});
