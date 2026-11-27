import { describe, expect, it } from "vitest";
import { adminErrorMessage } from "@/lib/admin-error";

function response(status: number, type: string, requestID = "") {
  return { status, headers: new Headers({
    "content-type": type,
    ...(requestID ? { "x-request-id": requestID } : {}),
  }) };
}
describe("503 diagnostic presentation", () => {
  it("identifies HTML 503 without assuming which proxy returned it", () => {
    const message = adminErrorMessage(response(503, "text/html; charset=utf-8"), null, "fallback");
    expect(message).toContain("HTML 503");
    expect(message).toContain("可能");
    expect(message).not.toContain("BUSINESS_API_UNAVAILABLE");
  });
  it("does not override a structured upstream error message", () => {
    expect(adminErrorMessage(response(503, "application/json"), { message: "管理服务暂时不可用" }, "fallback")).toBe("管理服务暂时不可用");
  });
  it("retains generic fallback for 503 JSON without a message", () => {
    expect(adminErrorMessage(response(503, "application/json"), null, "fallback")).toContain("管理服务暂不可用");
  });
  it("preserves request id and 401 semantics", () => {
    expect(adminErrorMessage(response(503, "text/html", "safe-req-001"), null, "fallback")).toContain("safe-req-001");
    expect(adminErrorMessage(response(401, "application/json"), null, "fallback")).toBe("管理会话已失效，请重新登录");
  });
});
