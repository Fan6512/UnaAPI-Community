// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { NextRequest } from "next/server";
import { POST as register } from "@/app/api/auth/register/route";
import { POST as login } from "@/app/api/auth/login/route";
import { POST as registrationCode } from "@/app/api/auth/registration-code/route";
import { POST as forgotPassword } from "@/app/api/auth/forgot-password/route";
import { POST as resetPassword } from "@/app/api/auth/reset-password/route";
import { POST as createKey } from "@/app/api/keys/route";
import { PATCH as changePassword } from "@/app/api/account/password/route";
import { GET as wechatStart } from "@/app/api/auth/wechat/start/route";
import { GET as wechatCallback } from "@/app/api/auth/wechat/callback/route";

function request(path: string, body: unknown) {
  return new NextRequest(`http://console.local${path}`, {
    method: path === "/api/account/password" ? "PATCH" : "POST",
    headers: {
      origin: "http://console.local",
      "content-type": "application/json",
      cookie: "una_access=access-token",
    },
    body: JSON.stringify(body),
  });
}

function queryRequest(path: string) {
  return new NextRequest(`http://console.local${path}`);
}

describe("console write-route Zod boundary", () => {
  beforeEach(() => {
    process.env.CONSOLE_ORIGIN = "http://console.local";
    vi.stubGlobal("fetch", vi.fn());
  });
  afterEach(() => {
    vi.unstubAllGlobals();
    delete process.env.CONSOLE_ORIGIN;
  });

  it.each([
    [register, "/api/auth/register", { email: "bad", password: "weak" }],
    [login, "/api/auth/login", { email: "bad", password: "secret" }],
    [registrationCode, "/api/auth/registration-code", { email: "bad" }],
    [forgotPassword, "/api/auth/forgot-password", { email: "bad" }],
    [resetPassword, "/api/auth/reset-password", { token: "bad", new_password: "password1" }],
    [createKey, "/api/keys", { name: "ok", unexpected: true }],
    [changePassword, "/api/account/password", { current_password: "old", new_password: "password" }],
  ])("rejects malformed input before forwarding %#", async (handler, path, body) => {
    const response = await handler(request(path, body));
    expect(response.status).toBe(400);
    expect(await response.json()).toMatchObject({ code: "VALIDATION_ERROR" });
    expect(fetch).not.toHaveBeenCalled();
  });

  it.each([
    [wechatStart, "/api/auth/wechat/start?return=/console&unexpected=x"],
    [wechatCallback, "/api/auth/wechat/callback?code=&state=state"],
    [wechatCallback, "/api/auth/wechat/callback?code=code"],
  ])("rejects malformed OAuth query before forwarding %#", async (handler, path) => {
    const response = await handler(queryRequest(path));
    expect(response.status).toBe(400);
    expect(await response.json()).toMatchObject({ code: "VALIDATION_ERROR" });
    expect(fetch).not.toHaveBeenCalled();
  });
});
