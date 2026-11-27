// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { NextRequest } from "next/server";
import { GET as listRequests } from "@/app/api/requests/route";
import { GET as requestDetail } from "@/app/api/requests/[request]/route";

function request(url: string) {
  return new NextRequest(url, {
    headers: { cookie: "una_admin_access=admin-token" },
  });
}

describe("admin request logs BFF", () => {
  beforeEach(() =>
    vi.stubGlobal(
      "fetch",
      vi
        .fn()
        .mockResolvedValue(
          new Response(JSON.stringify({ data: { items: [] } }), {
            status: 200,
            headers: { "content-type": "application/json" },
          }),
        ),
    ),
  );
  afterEach(() => vi.unstubAllGlobals());

  it("forwards bounded filters to the explicit request log path", async () => {
    const response = await listRequests(
      request(
        "http://admin.local/admin/api/requests?status=failed&limit=50&ignored=raw",
      ),
    );
    expect(response.status).toBe(200);
    const [url, init] = vi.mocked(fetch).mock.calls[0];
    expect(url).toBe(
      "http://127.0.0.1:8081/api/v1/admin/requests?status=failed&limit=50",
    );
    expect(init?.method).toBe("GET");
  });

  it("rejects malformed detail identifiers before forwarding", async () => {
    const response = await requestDetail(
      request("http://admin.local/admin/api/requests/bad%2Fid"),
      { params: Promise.resolve({ request: "bad/id" }) },
    );
    expect(response.status).toBe(400);
    expect(fetch).not.toHaveBeenCalled();
  });
});
