// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { NextRequest } from "next/server";
import { GET as modelStatus } from "@/app/api/models/status/route";
import { GET as usage } from "@/app/api/wallet/usage/route";
import { GET as wallet } from "@/app/api/wallet/route";
import { GET as transactions } from "@/app/api/wallet/transactions/route";
import { GET as referral } from "@/app/api/referral/me/route";
import { GET as settlements } from "@/app/api/referral/daily-settlements/route";
import { GET as recharges } from "@/app/api/payments/recharge-records/route";
import { dailySettlementsResponseSchema, rechargeRecordsResponseSchema, walletResponseSchema } from "@/lib/schemas";

type ReadHandler = (request: NextRequest) => Promise<Response>;

const validPayloads = {
  modelStatus: {data:[{model:"public-model",configuration_status:"ready",reason:"CONFIGURED",runtime_status:"unverified"}]},
  usage: { usage: [{ id: "0123456789abcdef", request_id_display: "0123…cdef", model: "public-model", created_at: "2026-10-20T05:36:29Z", prompt_tokens: 103, completion_tokens: 1352, cached_prompt_tokens: 0, cost: "0.002910", is_billed: true, charged_amount: "0.0029", status: "success" }] },
  wallet: { wallet: { id: "wallet-1", balance: "12.0000", freeze_balance: "1.0000", promo_balance: "2.0000", version: 3, updated_at: "2026-09-21T01:02:03Z" } },
  transactions: { transactions: [{ id: "tx-1", type: "consume", balance_scope: "available", amount: "-1.0000", balance_after: "11.0000", freeze_balance_after: "1.0000", promo_balance_after: "2.0000", transaction_no: "WT202609210001", created_at: "2026-09-21T01:02:03.123456789Z" }], next_cursor: "bmV4dA" },
  referral: { profile: { referral_code: "abc123", role: "agent", agent_status: "active" }, invite_count: 2, commission_account: { pending_amount: "0.0000", available_amount: "0.0000", frozen_amount: "0.0000", paid_amount: "5.0000" }, current_rule: { version: "v1", user_rebate_rate_bps: 100, agent_rebate_rate_bps: 200, withdraw_min_amount: "100.0000", default_payout_method: "alipay_manual", manual_review_threshold: "1000.0000", effective_from: "2026-09-21T01:02:03+08:00" } },
  settlements: { settlements: [{ id: "daily-1", business_date: "2026-09-20", basis_amount: "10.0000", rate_bps: 100, target_amount: "0.1000", applied_amount: "0.1000", status: "settled", updated_at: "2026-09-21T01:02:03Z" }], next_cursor: "bmV4dA" },
  recharges: { records: [{ source: "recharge" as const, credited_at: "2026-09-21T01:02:03Z", amount: "20.0000" }], next_cursor: "bmV4dA" },
};

function request(path: string, authenticated = true) {
  return new NextRequest(`http://console.local${path}`, {
    headers: authenticated ? { cookie: "una_access=server-token" } : undefined,
  });
}

function mockUpstream(payload: unknown, status = 200) {
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(JSON.stringify(payload), {
    status,
    headers: { "content-type": "application/json" },
  })));
}

const routes: readonly [string, ReadHandler, string, string, unknown][] = [
  ["modelStatus", modelStatus, "/api/models/status", "/api/v1/model-status", validPayloads.modelStatus],
  ["usage", usage, "/api/wallet/usage?limit=20", "/api/v1/wallet/usage?limit=20", validPayloads.usage],
  ["wallet", wallet, "/api/wallet", "/api/v1/wallet", validPayloads.wallet],
  ["transactions", transactions, "/api/wallet/transactions?limit=20&cursor=bmV4dA", "/api/v1/wallet/transactions?limit=20&cursor=bmV4dA", validPayloads.transactions],
  ["referral", referral, "/api/referral/me", "/api/v1/referral/me", validPayloads.referral],
  ["settlements", settlements, "/api/referral/daily-settlements?limit=20&cursor=bmV4dA", "/api/v1/referral/daily-settlements?limit=20&cursor=bmV4dA", validPayloads.settlements],
  ["recharges", recharges, "/api/payments/recharge-records?limit=20&cursor=bmV4dA", "/api/v1/payments/recharge-records?limit=20&cursor=bmV4dA", validPayloads.recharges],
];

describe("Batch 4 public read BFF routes", () => {
  beforeEach(() => { process.env.BUSINESS_API_URL = "http://business.local"; });
  afterEach(() => {
    vi.unstubAllGlobals();
    delete process.env.BUSINESS_API_URL;
  });

  it.each(routes)("validates and returns the %s contract without exposing the cookie token", async (_name, handler, path, upstreamPath, payload) => {
    mockUpstream(payload);
    const response = await handler(request(path));
    expect(response.status).toBe(200);
    expect(await response.json()).toEqual(payload);
    expect(response.headers.get("cache-control")).toContain("no-store");
    const [target, init] = vi.mocked(fetch).mock.calls[0];
    expect(String(target)).toBe(`http://business.local${upstreamPath}`);
    expect(new Headers(init?.headers).get("authorization")).toBe("Bearer server-token");
    expect(init?.body).toBeUndefined();
    expect(init?.cache).toBe("no-store");
    expect(String(target)).not.toContain("server-token");
  });

  it.each(routes)("rejects invalid or field-leaking %s upstream payloads", async (_name, handler, path, _upstreamPath, payload) => {
    mockUpstream({ ...(payload as Record<string, unknown>), internal_user_id: "secret" });
    const response = await handler(request(path));
    expect(response.status).toBe(502);
    expect(await response.json()).toMatchObject({ code: "INVALID_UPSTREAM_RESPONSE" });
  });

  it.each(routes)("requires authentication for %s before forwarding", async (_name, handler, path) => {
    vi.stubGlobal("fetch", vi.fn());
    const response = await handler(request(path, false));
    expect(response.status).toBe(401);
    expect(fetch).not.toHaveBeenCalled();
  });

  it.each([
    [modelStatus, "/api/models/status?user_id=other"],
    [usage, "/api/wallet/usage?user_id=other"],
    [usage, "/api/wallet/usage?limit=101"],
    [transactions, "/api/wallet/transactions?limit=0"],
    [settlements, "/api/referral/daily-settlements?limit=101"],
    [recharges, "/api/payments/recharge-records?user_id=other"],
    [recharges, "/api/payments/recharge-records?cursor=not+opaque"],
  ] as const)("rejects unapproved or invalid pagination before forwarding %#", async (handler, path) => {
    vi.stubGlobal("fetch", vi.fn());
    const response = await handler(request(path));
    expect(response.status).toBe(400);
    if (path.includes("cursor=")) expect(await response.json()).toMatchObject({ code: "INVALID_CURSOR" });
    expect(fetch).not.toHaveBeenCalled();
  });

  it.each([401, 403, 410, 500])("preserves sanitized upstream error status %s", async (status) => {
    mockUpstream({ code: "UPSTREAM_CODE", message: "safe", details: "secret" }, status);
    const response = await settlements(request("/api/referral/daily-settlements"));
    expect(response.status).toBe(status);
    expect(await response.json()).toEqual({ code: "UPSTREAM_CODE", message: "safe" });
  });

  it.each([
    "2026-09-21T01:02:03Z",
    "2026-09-21T01:02:03+08:00",
    "2026-09-21T01:02:03.1Z",
    "2026-09-21T01:02:03.123456789-05:30",
    "2024-02-29T23:59:59Z",
  ])("accepts semantic RFC3339/RFC3339Nano timestamp %s", (updated_at) => {
    expect(walletResponseSchema.safeParse({ ...validPayloads.wallet, wallet: { ...validPayloads.wallet.wallet, updated_at } }).success).toBe(true);
  });

  it.each([
    "2026-02-30T01:02:03Z",
    "2025-02-29T01:02:03Z",
    "2026-09-21T25:02:03Z",
    "2026-09-21T01:99:03Z",
    "2026-09-21T01:02:60Z",
    "2026-09-21T01:02:03+99:99",
  ])("rejects semantically invalid timestamp %s", (updated_at) => {
    expect(walletResponseSchema.safeParse({ ...validPayloads.wallet, wallet: { ...validPayloads.wallet.wallet, updated_at } }).success).toBe(false);
  });

  it.each(["2026-09-20", "2024-02-29"])("accepts semantic business date %s", (business_date) => {
    expect(dailySettlementsResponseSchema.safeParse({ settlements: [{ ...validPayloads.settlements.settlements[0], business_date }] }).success).toBe(true);
  });

  it.each(["2026-00-20", "2026-13-01", "2026-02-30", "2025-02-29"])("rejects invalid business date %s", (business_date) => {
    expect(dailySettlementsResponseSchema.safeParse({ settlements: [{ ...validPayloads.settlements.settlements[0], business_date }] }).success).toBe(false);
  });

  it("applies semantic timestamp validation to recharge records", () => {
    expect(rechargeRecordsResponseSchema.safeParse({ records: [{ source: "recharge" as const, credited_at: "2026-04-31T01:02:03Z", amount: "1.0000" }] }).success).toBe(false);
  });

  it("accepts mixed recharge sources and rejects unknown or private fields", async () => {
    const ordinary = validPayloads.recharges.records[0];
    const code = { ...ordinary, source: "recharge_code", amount: "1.2500" };
    const payload = { records: [ordinary, code] };
    mockUpstream(payload);
    const response = await recharges(request("/api/payments/recharge-records"));
    expect(response.status).toBe(200);
    expect(await response.json()).toEqual(payload);
    for (const record of [{ ...code, source: "other" }, { ...code, source: null }, { ...code, payer_email: "private@example.test" }]) {
      expect(rechargeRecordsResponseSchema.safeParse({ records: [record] }).success).toBe(false);
    }
  });

  it("defaults only omitted legacy recharge sources and preserves explicit code sources", () => {
    const legacy = { credited_at: "2026-09-21T01:02:03Z", amount: "20.0000" };
    const code = { ...legacy, source: "recharge_code" };
    expect(rechargeRecordsResponseSchema.parse({ records: [legacy, code] }).records).toEqual([
      { ...legacy, source: "recharge" }, code,
    ]);
  });
});
