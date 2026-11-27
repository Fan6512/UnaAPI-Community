// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { NextRequest } from "next/server";
import { GET as agents } from "@/app/api/agents/route";
import { GET as withdrawals } from "@/app/api/withdrawals/route";
import { PATCH as retiredWithdrawal } from "@/app/api/withdrawals/[id]/route";
afterEach(() => { vi.unstubAllGlobals(); delete process.env.ADMIN_ORIGIN; });
describe("referral compatibility", () => {
 it("forwards actual profile pagination and excludes invented search filters", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({ profiles: [] }))));
  const request = new NextRequest("http://admin.local/admin/api/agents?limit=21&offset=40&agent_status=paused&search=ignored", { headers: { cookie: "una_admin_access=fixture" } });
  expect((await agents(request)).status).toBe(200);
  expect(vi.mocked(fetch).mock.calls[0][0]).toBe("http://127.0.0.1:8081/api/v1/admin/agents?role=agent&limit=21&offset=40&agent_status=paused");
 });
 it("keeps withdrawal reads in their original envelope", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({ withdrawals: [] }))));
  const request = new NextRequest("http://admin.local/admin/api/withdrawals?limit=21&offset=0&status=paid", { headers: { cookie: "una_admin_access=fixture" } });
  expect(await (await withdrawals(request)).json()).toEqual({ withdrawals: [] });
 });
 it("rejects retired payout commands without forwarding them", async () => {
  process.env.ADMIN_ORIGIN = "http://admin.local";
  vi.stubGlobal("fetch", vi.fn());
  const request = new NextRequest("http://admin.local/admin/api/withdrawals/legacy", { method: "PATCH", headers: { origin: "http://admin.local", cookie: "una_admin_access=fixture", "content-type": "application/json" }, body: JSON.stringify({ action: "approve", reason: "fixture reason" }) });
  expect((await retiredWithdrawal(request, { params: Promise.resolve({ id: "legacy" }) })).status).toBe(410);
  expect(fetch).not.toHaveBeenCalled();
 });
});
