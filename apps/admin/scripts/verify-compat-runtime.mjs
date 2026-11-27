import assert from "node:assert/strict";
import { createServer } from "node:http";

// 仅用于隔离的假后端，不连接数据库或真实管理员账号。
const mode = process.argv[2];
const principal = (role) => ({ user_id: "f".repeat(32), email: `fixture-${role}@example.invalid`, role, assurance: "mfa", authenticated_at: "2026-10-11T00:00:00Z" });
const tokens = (role) => ({ access_token: `fixture-${role}`, refresh_token: `fixture-refresh-${role}`, expires_in: 900, token_type: "Bearer", principal: principal(role) });
if (mode === "fixture") {
  createServer(async (req, res) => {
    const path = new URL(req.url, "http://fixture").pathname;
    let text = "";
    for await (const chunk of req) text += chunk;
    const body = text ? JSON.parse(text) : {};
    const role = req.headers.authorization === "Bearer fixture-admin" ? "admin" : "viewer";
    let status = 200, payload;
    if (path.endsWith("/auth/login")) payload = { stage: "mfa_verification", challenge_token: body.email.startsWith("fixture-admin") ? "fixture-admin" : "fixture-viewer", expires_in: 300 };
    else if (path.endsWith("/auth/mfa/verify")) payload = tokens(body.challenge === "fixture-admin" ? "admin" : "viewer");
    else if (path.endsWith("/auth/refresh")) payload = tokens(body.refresh_token === "fixture-refresh-admin" ? "admin" : "viewer");
    else if (path.endsWith("/auth/me")) payload = { principal: principal(role) };
    else if (req.method !== "GET" || path.includes("/settings/") && role !== "admin") { status = 403; payload = { code: "FORBIDDEN", message: "测试只读账号无写权限" }; }
    else payload = { data: [] };
    res.writeHead(status, { "content-type": "application/json" });
    res.end(JSON.stringify(payload));
  }).listen(18081, process.env.FIXTURE_HOST || "127.0.0.1", () => console.log("隔离假后端已启动"));
} else if (mode === "verify") {
  const origin = new URL(process.argv[3]);
  assert.equal(origin.hostname, "127.0.0.1", "只允许回环隔离环境");
  const request = (path, options = {}) => fetch(new URL(`/admin${path}`, origin), { ...options, redirect: "manual" });
  const post = (path, cookie, body) => request(path, { method: "POST", headers: { origin: origin.origin, cookie, "content-type": "application/json" }, body: JSON.stringify(body) });
  const login = await request("/login");
  assert.equal(login.status, 200);
  assert.match(await login.text(), /管理员邮箱/);
  assert.equal((await request("/api/auth/me")).status, 401);
  for (const role of ["viewer", "admin"]) {
    const challenge = await post("/api/auth/login", "", { email: principal(role).email, password: "FixtureOnly123456" });
    assert.equal(challenge.status, 200);
    assert.deepEqual(await challenge.json(), { stage: "mfa_verification", expires_in: 300 });
    const challengeCookie = challenge.headers.getSetCookie().find((v) => v.startsWith("una_admin_challenge="));
    assert.ok(challengeCookie);
    const verified = await post("/api/auth/mfa/verify", challengeCookie.split(";")[0], { code: "123456" });
    assert.equal(verified.status, 200);
    assert.deepEqual((await verified.json()).principal, principal(role));
    const authCookies = verified.headers.getSetCookie();
    assert.ok(authCookies.some((v) => v.startsWith("una_admin_access=") && /HttpOnly/i.test(v) && v.includes("Path=/admin")));
    const cookie = `una_admin_access=fixture-${role}`;
    const page = await request("/dashboard", { headers: { cookie } });
    assert.equal(page.status, 200);
    const html = await page.text();
    assert.match(html, role === "admin" ? /Administrator/ : /Viewer/);
    const settings = await request("/settings", { headers: { cookie } });
    if (role === "viewer") {
      assert.equal(settings.status, 307);
      assert.equal(settings.headers.get("location"), "/admin/dashboard");
      for (const path of ["/agents", "/withdrawals"]) assert.equal((await request(path, { headers: { cookie } })).status, 307);
      const write = await post(`/api/risk/1/action`, cookie, { expected_version: 1, action: "accept", reason: "隔离验证" });
      assert.equal(write.status, 403);
    } else {
      assert.equal(settings.status, 200);
      assert.match(await settings.text(), /只读账号/);
    }
    const refreshed = await post("/api/auth/refresh", `una_admin_refresh=fixture-refresh-${role}`, {});
    assert.equal(refreshed.status, 200);
    assert.deepEqual((await refreshed.json()).principal, principal(role));
  }
  console.log("PASS: 登录、匿名拒绝、MFA/BFF Cookie、admin/viewer 页面、viewer 写入拒绝、刷新；仅假后端");
} else throw new Error("用法：node verify-compat-runtime.mjs fixture | verify http://127.0.0.1:端口");
