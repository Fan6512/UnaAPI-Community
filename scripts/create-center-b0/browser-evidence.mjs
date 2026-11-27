#!/usr/bin/env node
// B0-A browser evidence: A1 routing/session matrix, A4 HAR capture, A6 transport contract.
// All traffic is forced to 127.0.0.1; any external request is aborted and recorded.
//
// Usage: node scripts/create-center-b0/browser-evidence.mjs --base http://127.0.0.1:4173 --out <evidence/b0-a>

import assert from "node:assert/strict";
import { runInNewContext } from "node:vm";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";

const argv = process.argv.slice(2);
const arg = (name) => argv.includes(name) ? argv[argv.indexOf(name) + 1] : undefined;
const BASE = arg("--base") || "http://127.0.0.1:4173";
const OUT = resolve(arg("--out") || ".ai/evidence/2026-11-09-unaapi-create-center-b0/b0-a");
mkdirSync(join(OUT, "logs"), { recursive: true });
mkdirSync(join(OUT, "har"), { recursive: true });
mkdirSync(join(OUT, "results"), { recursive: true });
mkdirSync(join(OUT, "screenshots"), { recursive: true });

const blocked = [];
async function newContext(browser, options = {}) {
    const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, ...options });
    await context.route("**/*", (route) => {
        const url = new URL(route.request().url());
        if (url.hostname === "127.0.0.1" || url.hostname === "localhost") return route.continue();
        blocked.push(`${route.request().method()} ${url.origin}${url.pathname}`);
        return route.abort();
    });
    return context;
}

async function cookieContext(browser, state) {
    const context = await newContext(browser);
    await context.addCookies([{ name: "b0a_session", value: state, url: BASE }]);
    return context;
}

function summarize(text, limit = 160) {
    return text.replace(/\s+/g, " ").trim().slice(0, limit);
}

// A page counts as reached only when the rendered body is real content, not the 404 shell.
async function pageRendered(page) {
    return page.evaluate(() => {
        const text = document.body.innerText || "";
        return text.trim().length > 40 && !text.includes("404 页面不存在");
    });
}

function classifyRequests(requests) {
    const patterns = [
        ["session", /^\/api\/auth\/session$/],
        ["features", /^\/api\/features$/],
        ["model_catalog", /^\/api\/model-catalog$/],
        ["quote", /^\/api\/(models\/[^/]+\/quote|model-catalog\/quote)$/],
        ["task_list", /^\/api\/(tasks|workbench\/tasks)(\?|$)/, "GET"],
        ["task_create", /^\/api\/(workbench\/)?tasks$/, "POST"],
        ["task_detail", /^\/api\/tasks\/[^/]+$/, "GET"],
        ["task_cancel", /^\/api\/tasks\/[^/]+\/cancel$/, "POST"],
        ["task_retry", /^\/api\/tasks\/[^/]+\/retry$/, "POST"],
        ["task_recover_media", /^\/api\/tasks\/[^/]+\/recover-media$/, "POST"],
        ["task_assets", /^\/api\/tasks\/[^/]+\/assets$/, "GET"],
        ["resources_access", /^\/api\/resources\/access$/, "POST"],
        ["storage_usage", /^\/api\/resources\/storage-usage$/, "GET"],
        ["sse_text_events", /^\/api\/tasks\/[^/]+\/text-events$/, "GET"],
        ["upload", /^\/api\/resources$/, "POST"],
        ["plugins", /^\/api\/plugins\/status$/],
    ];

    const targets = {
        session: '/api/create/v1/session', features: '/api/create/v1/features', model_catalog: '/api/create/v1/models',
        quote: '/api/create/v1/models/{model_id}/quote', task_list: '/api/create/v1/tasks', task_create: '/api/create/v1/tasks',
        task_detail: '/api/create/v1/tasks/{task_id}', task_cancel: '/api/create/v1/tasks/{task_id}/cancel',
        task_retry: '/api/create/v1/tasks/{task_id}/retry', task_recover_media: '/api/create/v1/tasks/{task_id}/recover-media',
        task_assets: '/api/create/v1/tasks/{task_id}/assets', resources_access: '/api/create/v1/resources/access',
        storage_usage: '/api/create/v1/resources/storage-usage', sse_text_events: '/api/create/v1/tasks/{task_id}/text-events',
        upload: '/api/create/v1/resources',
    };
    return patterns.map(([name, legacy, method]) => {
        const target = targets[name] || null;
        const v11 = target && new RegExp('^' + target.replace(/\{[^}]+\}/g, '[^/]+') + '$');
        const matching = requests.filter(r => (!method || r.method === method) &&
            (legacy.test(r.path.split('?')[0]) || v11?.test(r.path.split('?')[0])));
        const counts = source => Object.fromEntries(['legacy', 'v1_1'].map(api => [api,
            matching.filter(r => r.source === source && (r.path.startsWith('/api/create/v1/') ? 'v1_1' : 'legacy') === api).length]));
        return { name, legacy_pattern: legacy.source, target, mapping_only: true,
            ui: counts('ui'), contract: counts('contract'), unclassified: counts('unclassified') };
    });
}

function aggregateChecks(statuses) {
    if (statuses.includes("FAIL")) return "FAIL";
    return statuses.length > 0 && statuses.every(status => status === "PASS") ? "PASS" : "NOT_RUN";
}

// FAIL dominates, pending or invalid input never passes, empty gate is NOT_RUN.
function gateStatus(values) {
    if (values.some(value => value === false || value === "FAIL")) return "FAIL";
    if (values.length === 0 || values.some(value => value !== true && value !== "PASS")) return "NOT_RUN";
    return "PASS";
}

function rangeCounts(requests) {
    const counts = { all: 0, media: 0, by_source: { ui: { all: 0, media: 0 }, contract: { all: 0, media: 0 }, unclassified: { all: 0, media: 0 } } };
    for (const request of requests) {
        const headers = Array.isArray(request.headers) ? request.headers.map(header => header.name) : Object.keys(request.headers || {});
        if (!headers.some(name => name.toLowerCase() === "range")) continue;
        const source = Object.hasOwn(counts.by_source, request.source) ? request.source : "unclassified";
        const media = ["image", "media"].includes(request.resource_type) || /^\/create\/(mock-assets|b0a-access)\//.test(request.path);
        counts.all += 1;
        counts.by_source[source].all += 1;
        if (media) {
            counts.media += 1;
            counts.by_source[source].media += 1;
        }
    }
    return counts;
}

function harRangeCounts(har) {
    return rangeCounts(har.log.entries.map(entry => ({
        path: new URL(entry.request.url).pathname,
        headers: entry.request.headers,
        resource_type: entry._resourceType,
        source: entry.request.headers.some(header => header.name.toLowerCase() === "x-b0a-evidence-source" && header.value === "contract") ? "contract" : entry._b0a_source,
    })));
}

if (argv.includes('--self-test')) {
    const rows = classifyRequests([
        { method: 'POST', path: '/api/workbench/tasks', source: 'ui' },
        { method: 'POST', path: '/api/create/v1/tasks?q=1', source: 'ui' },
        { method: 'POST', path: '/api/tasks/id/cancel', source: 'contract' },
        { method: 'POST', path: '/api/create/v1/tasks/id/cancel', source: 'contract' },
        { method: 'GET', path: '/api/create/v1/models', source: 'ui' },
        { method: 'POST', path: '/api/create/v1/models/id/quote', source: 'unclassified' },
    ]);
    assert.deepEqual(rows.find(r => r.name === 'task_create').ui, { legacy: 1, v1_1: 1 });
    assert.deepEqual(rows.find(r => r.name === 'task_cancel').ui, { legacy: 0, v1_1: 0 });
    assert.deepEqual(rows.find(r => r.name === 'task_cancel').contract, { legacy: 1, v1_1: 1 });
    assert.equal(rows.find(r => r.name === 'model_catalog').ui.v1_1, 1);
    assert.equal(rows.find(r => r.name === 'quote').unclassified.v1_1, 1);
    const cases = [];
    const check = (name, test) => { test(); cases.push(name); };
    const fixture = () => ({
        sse: { pass: true }, assets: { pass: true }, upload_range: { pass: true },
        session_invalidation: { pass: true }, error_dto: { pass: true },
        upload_controls: [{ disabled: true }, { disabled: true }], page_error: { status: "PASS" },
        ui_convergence: { pageHookPresent: false, status: "PASS" },
        page_timeout: { status: "PASS" }, page_offline: { status: "PASS" },
    });
    const script = readFileSync(new URL(import.meta.url), "utf8");
    const aggregation = script.slice(script.lastIndexOf("a6.upload_controls_pass ="), script.lastIndexOf("const report ="));
    const reportLine = script.split("\n").find(line => line.startsWith("const report ="));
    const evaluate = a6 => runInNewContext(aggregateChecks.toString() + "\n" + gateStatus.toString() + "\n" + aggregation + reportLine + "; report;", { a6, a1: {}, a4: {}, blocked: [] });
    check("eight required and page checks PASS", () => {
        const result = evaluate(fixture());
        assert.equal(Object.keys(result.a6.checks).length, 8);
        assert.equal(result.a6.status, "PASS");
        assert.equal(result.f05_b1a.status, "PASS");
        assert.equal(result.exit_code, 1); // A4 evidence absent keeps the gate closed.
    });
    for (const key of ["sse", "assets", "upload_range", "session_invalidation", "error_dto", "upload_controls", "page_error", "page_hook_absent"]) {
        check(`required ${key} failure`, () => {
            const a6 = fixture();
            if (key === "upload_controls") a6.upload_controls[0].disabled = false;
            else if (key === "page_error") a6.page_error.status = "FAIL";
            else if (key === "page_hook_absent") a6.ui_convergence.pageHookPresent = true;
            else a6[key].pass = false;
            assert.equal(evaluate(a6).a6.status, "FAIL");
        });
    }
    const matrix = [];
    for (const key of ["ui_convergence", "page_timeout", "page_offline"]) {
        for (const status of ["FAIL", "NOT_RUN", "PASS", "unknown", undefined]) {
            check(`${key} ${status} never gates B0-A`, () => {
                const a6 = fixture();
                a6[key].status = status;
                const report = evaluate(a6);
                const expected = status === "FAIL" ? "FAIL" : status === "PASS" ? "PASS" : "NOT_RUN";
                assert.equal(report.a6.status, "PASS");
                assert.equal(report.f05_b1a.status, expected);
                assert.equal(report.exit_code, 1); // A4 evidence absent keeps the gate closed.
                matrix.push({ page: key, input: status ?? "missing", a6: report.a6.status, f05: report.f05_b1a.status });
            });
        }
    }
    for (const status of ["NOT_RUN", "unknown", undefined]) {
        check(`required page_error ${status} never PASS`, () => {
            const a6 = fixture(); a6.page_error.status = status;
            assert.equal(evaluate(a6).a6.status, "NOT_RUN");
        });
    }
    check("FAIL dominates pending or invalid", () => assert.equal(aggregateChecks(["FAIL", "NOT_RUN", undefined]), "FAIL"));
    check("empty checks never PASS", () => assert.equal(aggregateChecks([]), "NOT_RUN"));
    check("unknown required never PASS", () => {
        const a6 = fixture(); a6.sse.pass = undefined;
        assert.equal(evaluate(a6).a6.status, "NOT_RUN");
    });
    const rangeRequests = [
        { source: "ui", path: "/api/features", headers: { RaNgE: "bytes=0-1" } },
        { source: "ui", path: "/create/mock-assets/pixel.png", headers: {} },
        { source: "ui", path: "/create/mock-assets/video.mp4", headers: { RANGE: "bytes=0-1" } },
        { source: "contract", path: "/create/b0a-access/1.png", headers: { Range: "bytes=0-1" } },
        { source: "contract", path: "/api/features", headers: { range: "bytes=0-1" } },
        { source: "unclassified", path: "/other", resource_type: "media", headers: { range: "" } },
    ];
    check("non-media Range is counted", () => assert.equal(rangeCounts([rangeRequests[0]]).all, 1));
    check("ordinary media is not counted", () => assert.equal(rangeCounts([rangeRequests[1]]).all, 0));
    const range = rangeCounts(rangeRequests);
    check("all/media and UI/contract totals", () => {
        assert.equal(range.all, 5); assert.equal(range.media, 3);
        assert.deepEqual(range.by_source.ui, { all: 2, media: 1 });
        assert.deepEqual(range.by_source.contract, { all: 2, media: 1 });
    });
    const har = { log: { entries: rangeRequests.map(request => ({
        _b0a_source: request.source, _resourceType: request.resource_type,
        request: { url: "http://127.0.0.1" + request.path, headers: Object.entries(request.headers).map(([name, value]) => ({ name, value })) },
    })) } };
    check("HAR uses real case-insensitive headers", () => assert.deepEqual(harRangeCounts(har), range));
    check("HAR contract marker wins over unknown source", () => {
        const sample = { log: { entries: [{ _b0a_source: "unclassified", request: { url: "http://127.0.0.1/api/features", headers: [{ name: "rAnGe", value: "bytes=0-1" }, { name: "X-B0A-Evidence-Source", value: "contract" }] } }] } };
        assert.equal(harRangeCounts(sample).by_source.contract.all, 1);
    });
    check("URL issuance cleanup preserves live entries", () => {
        const mock = readFileSync(new URL("./mock-bff.mjs", import.meta.url), "utf8");
        const cleanup = mock.split("\n").find(line => line.includes("of accessUrls) if (expires <="));
        const accessUrls = new Map([["expired", 99], ["boundary", 100], ["live", 101]]);
        runInNewContext(cleanup, { accessUrls, Date: { now: () => 100 } });
        assert.deepEqual([...accessUrls.keys()], ["live"]);
    });
    const result = { status: "PASS", tests: cases.length, cases, matrix, range, retained_f05: "NOT_RUN", gate: "A4 + A6-B0A-transport" };
    if (arg("--out")) writeFileSync(join(OUT, "unit-results.json"), JSON.stringify(result, null, 2) + "\n");
    console.log(JSON.stringify(result));
    console.log('PASS A4 classifier self-test');
    process.exit(0);
}

if (argv.includes('--reclassify')) {
    const original = JSON.parse(readFileSync(join(OUT, 'results', 'A4-har-coverage.json'), 'utf8'));
    const har = JSON.parse(readFileSync(join(OUT, 'har', 'A4-active-pages.har'), 'utf8'));
    const boundary = original.requests.findIndex(r => r.path === original.contract_level[0].path);
    assert.ok(boundary >= 0, 'manual request boundary missing');
    const pending = [...original.contract_level];
    const requests = original.requests.map((r, i) => {
        if (i < boundary) return { ...r, source: 'ui' };
        const match = pending.findIndex(c => c.method === r.method && c.path === r.path);
        if (match < 0) return { ...r, source: 'unclassified' };
        pending.splice(match, 1);
        return { ...r, source: 'contract' };
    });
    assert.equal(pending.length, 0);
    for (const r of requests) assert.ok(har.log.entries.some(e => e.request.method === r.method &&
        new URL(e.request.url).pathname + new URL(e.request.url).search === r.path));
    const result = { generated_at: new Date().toISOString(), mode: 'historical HAR reclassification; no browser rerun',
        original_pr_head: 'b0fb5ab3bbfb3aea03e0f5e3b0c47a81a8b06dda', main_baseline: '85bb1f97e6dcc3e98f5f076bf78f23c942f69cf6',
        a4: { status: 'FAIL', acceptance: 'strict detailed A4 task items', coverage: classifyRequests(requests), requests },
        a6: { status: 'FAIL', short_url: { status: 'NOT_RUN', pass: false,
            reason: 'Mock returns identical URL with 600000ms TTL; no expiry simulation. Original 404 used unrelated nonexistent URL.' }, range_disabled: 'NOT_PROVEN' },
        unevaluated: ['real identity', 'funds', 'SSRF'], overall: 'FAIL' };
    assert.equal(result.a4.coverage.find(r => r.name === 'task_cancel').ui.legacy, 0);
    assert.equal(result.a4.coverage.find(r => r.name === 'quote').ui.legacy, 0);
    writeFileSync(join(OUT, 'results', 'audit-correction.json'), JSON.stringify(result, null, 2) + '\n');
    console.log('PASS historical HAR reclassification; A4 FAIL; A6 FAIL; short URL NOT_RUN; B0-A FAIL');
    process.exit(0);
}
const { chromium } = await import(process.env.B0_PLAYWRIGHT_MODULE || "playwright");

const browser = await chromium.launch({ executablePath: process.env.B0_CHROMIUM_PATH });

// ---------- A1: routing + deep reload + static + fallback ----------
const a1 = { generated_at: new Date().toISOString(), base: BASE, routing: [], reload: [], static: {}, fallback: {}, sessions: [] };
const routeCases = [
    ["/create", "/create/toolbox/image"],
    ["/create/", "/create/toolbox/image"],
    ["/create/create", "/create/toolbox/image"],
    ["/create/toolbox/image", "/create/toolbox/image"],
    ["/create/toolbox/video", "/create/toolbox/video"],
    ["/create/tasks", "/create/tasks"],
];
{
    const context = await cookieContext(browser, "active");
    const page = await context.newPage();
    const navs = [];
    page.on("framenavigated", (frame) => {
        if (frame === page.mainFrame()) navs.push(new URL(frame.url()).pathname);
    });
    for (const [from, expected] of routeCases) {
        navs.length = 0;
        const response = await page.goto(BASE + from, { waitUntil: "networkidle", timeout: 60000 });
        const actual = new URL(page.url()).pathname;
        a1.routing.push({ from, expected, actual, http_status: response?.status() || 0, navigation_chain: [...navs], pass: actual === expected && response?.status() === 200 });
    }
    for (const target of ["/create/toolbox/image", "/create/toolbox/video", "/create/tasks"]) {
        navs.length = 0;
        await page.goto(BASE + target, { waitUntil: "networkidle" });
        const response = await page.reload({ waitUntil: "networkidle" });
        const actual = new URL(page.url()).pathname;
        a1.reload.push({ target, actual, http_status: response?.status() || 0, navigation_chain: [...navs], pass: actual === target && response?.status() === 200 });
    }
    // Static resource health on the three pages.
    const staticResponses = [];
    page.on("response", (response) => {
        const url = new URL(response.url());
        if (url.pathname.startsWith("/create/assets/")) staticResponses.push({ path: url.pathname, status: response.status() });
    });
    for (const target of ["/create/toolbox/image", "/create/toolbox/video", "/create/tasks"]) {
        await page.goto(BASE + target, { waitUntil: "networkidle" });
    }
    const failures = staticResponses.filter((item) => item.status >= 400);
    a1.static = { requests: staticResponses.length, failures, pass: failures.length === 0 };
    // API errors must stay JSON; only navigation paths may fall back to index.html.
    a1.fallback = await page.evaluate(async () => {
        const api = await fetch("/api/b0a-not-mocked", { headers: { accept: "application/json" } });
        const apiType = api.headers.get("content-type") || "";
        const apiBody = await api.text();
        const nav = await fetch("/create/not-a-page", { headers: { accept: "text/html" } });
        const navType = nav.headers.get("content-type") || "";
        return {
            api: { status: api.status, contentType: apiType, bodyPrefix: apiBody.slice(0, 80), isHtml: apiType.includes("text/html") },
            navigation: { status: nav.status, contentType: navType, isHtml: navType.includes("text/html") },
        };
    });
    a1.fallback.pass = a1.fallback.api.status === 404 && !a1.fallback.api.isHtml && a1.fallback.navigation.status === 200 && a1.fallback.navigation.isHtml;
    await context.close();
}

// ---------- A1: five session states ----------
for (const state of ["active", "anonymous", "expired", "logged_out", "banned"]) {
    const context = await cookieContext(browser, state);
    const page = await context.newPage();
    let sessionStatus = 0;
    page.on("response", (response) => {
        if (new URL(response.url()).pathname === "/api/auth/session") sessionStatus = response.status();
    });
    const errors = [];
    page.on("pageerror", (error) => errors.push(error.message));
    await page.goto(`${BASE}/create/toolbox/image`, { waitUntil: "networkidle", timeout: 60000 }).catch((error) => errors.push(`goto: ${error.message}`));
    await page.waitForTimeout(800);
    if (state === "logged_out") {
        // Simulate the logout transport (the BFF clears the session cookie) and re-enter.
        await page.evaluate(async () => {
            await fetch("/api/auth/logout", { method: "POST", credentials: "include" });
        });
        await page.goto(`${BASE}/create/toolbox/image`, { waitUntil: "networkidle" });
        await page.waitForTimeout(500);
    }
    const path = new URL(page.url()).pathname;
    const body = await page.locator("body").innerText();
    const loginVisible = path.startsWith("/create/login");
    const isActive = path === "/create/toolbox/image" && body.includes("创作工作台");
    a1.sessions.push({
        state,
        final_path: path,
        session_http_status: sessionStatus,
        login_visible: loginVisible,
        workspace_visible: isActive,
        page_errors: errors.slice(0, 5),
        snippet: summarize(body),
        pass: state === "active" ? isActive : loginVisible,
    });
    await page.screenshot({ path: join(OUT, "screenshots", `A1-session-${state}.png`) });
    await context.close();
}

// ---------- A4: HAR + UI-driven request capture ----------
const harPath = join(OUT, "har", "A4-active-pages.har");
const a4 = { generated_at: new Date().toISOString(), har: harPath, pages: [], ui_actions: [], contract_level: [], coverage: {}, forbidden_chunks: [], forbidden_modules: null, plugin_store_reads: [], upload_range_observations: {} };
{
    const context = await newContext(browser, { recordHar: { path: harPath, content: "embed", mode: "full" } });
    await context.addCookies([{ name: "b0a_session", value: "active", url: BASE }]);
    const page = await context.newPage();
    const requests = [];
    let source = "ui";
    page.on("request", (request) => {
        const url = new URL(request.url());
        if (url.origin !== BASE) return;
        const headers = request.headers();
        requests.push({
            method: request.method(), path: url.pathname + url.search,
            source: headers["x-b0a-evidence-source"] === "contract" ? "contract" : source,
            resource_type: request.resourceType(),
            headers: Object.fromEntries(Object.entries(headers).filter(([name]) => /^(range|x-b0a-evidence-source)$/i.test(name))),
            started_at: Math.floor(request.timing().startTime),
        });
    });

    // 1) Task center: list, detail, retry, recover-media (all UI clicks).
    await page.goto(`${BASE}/create/tasks`, { waitUntil: "networkidle" });
    await page.waitForTimeout(600);
    a4.ui_actions.push({ action: "open-tasks-list", ok: true });
    a4.pages.push({ path: "/create/tasks", landed: new URL(page.url()).pathname, rendered: await pageRendered(page) });
    for (const [prompt, expected] of [
        ["B0A retry candidate", "retry"],
        ["B0A recover-media candidate", "recover-media"],
    ]) {
        const locator = page.locator(`text=${prompt}`).first();
        if ((await page.locator(`text=${prompt}`).count()) === 0) {
            a4.ui_actions.push({ action: expected, ok: false, reason: "fixture row not rendered" });
            continue;
        }
        await locator.click();
        await page.waitForTimeout(600);
        const button = page.getByRole("button", { name: expected === "retry" ? "重试任务" : "重试保存" }).last();
        const visible = await button.count();
        if (visible) {
            await button.click();
            await page.waitForTimeout(1200);
        }
        a4.ui_actions.push({ action: expected, ok: Boolean(visible), request: expected === "retry" ? "POST /api/tasks/{id}/retry" : "POST /api/tasks/{id}/recover-media" });
        await page.getByRole("button", { name: "关闭" }).last().click().catch(() => undefined);
        await page.waitForTimeout(300);
    }

    // 2) Image workbench: submit a Mock task with the upstream UI.
    await page.goto(`${BASE}/create/toolbox/image`, { waitUntil: "networkidle" });
    await page.waitForTimeout(600);
    a4.pages.push({ path: "/create/toolbox/image", landed: new URL(page.url()).pathname, rendered: await pageRendered(page) });
    const textarea = page.locator("textarea").first();
    await textarea.fill("B0A mock submission prompt");
    await page.keyboard.press("Control+Enter");
    await page.waitForTimeout(2000);
    a4.ui_actions.push({ action: "submit-image-workbench", ok: true, note: "Ctrl+Enter submit; upstream posts /api/workbench/tasks" });

    // 3) Contract-level browser requests for endpoints the upstream UI does not call.
    source = "unclassified";
    a4.contract_level = await page.evaluate(async () => {
        const results = [];
        const call = async (label, method, path, body) => {
            const response = await fetch(path, { method, headers: { "x-b0a-evidence-source": "contract", ...(body ? { "content-type": "application/json" } : {}) }, body: body ? JSON.stringify(body) : undefined, credentials: "include" });
            results.push({ label, method, path, status: response.status, contentType: response.headers.get("content-type") || "" });
            return response;
        };
        await call("task-cancel", "POST", "/api/tasks/22222222-2222-4222-8222-222222222222/cancel");
        await call("task-assets", "GET", "/api/tasks/11111111-1111-4111-8111-111111111111/assets");
        await call("resources-access", "POST", "/api/resources/access", [{ resourceId: "res-b0a-image", purpose: "display", variant: "original" }]);
        const sse = await fetch("/api/tasks/22222222-2222-4222-8222-222222222222/text-events", { headers: { "x-b0a-evidence-source": "contract" } });
        results.push({ label: "text-events", method: "GET", path: "/api/tasks/22222222-2222-4222-8222-222222222222/text-events", status: sse.status, contentType: sse.headers.get("content-type") || "" });
        await sse.body?.cancel();
        return results;
    });
    // 3b) Video workbench belongs to the same A4 page set and must be captured in the same HAR.
    source = "ui";
    await page.goto(`${BASE}/create/toolbox/video`, { waitUntil: "networkidle" });
    await page.waitForTimeout(600);
    a4.pages.push({ path: "/create/toolbox/video", landed: new URL(page.url()).pathname, rendered: await pageRendered(page) });
    source = "unclassified";
    await page.waitForTimeout(500);
    a4.requests = requests;
    const jsChunks = requests.filter((item) => item.resource_type === "script").map((item) => item.path);
    const forbiddenPatterns = [/canvas/i, /create\/index/i, /agent/i, /plugin/i, /tldraw/i, /projects/i, /admin/i];
    a4.forbidden_chunks = [...new Set(jsChunks.filter((path) => forbiddenPatterns.some((pattern) => pattern.test(path))))];
    const range = rangeCounts(requests);
    a4.upload_range_observations = {
        ui_upload_requests: requests.filter((item) => item.source === "ui" && item.method === "POST" && item.path === "/api/resources").length,
        ui_range_requests: range.by_source.ui.all,
        ui_media_range_requests: range.by_source.ui.media,
        range,
        range_definition: "Header presence, case-insensitive; media = image/media resource type or local mock-assets/b0a-access path",
    };
    await context.close();
}

// A4 module evidence: chunk names are bundler output, so prove execution by content and by storage access.
{
    const context = await newContext(browser);
    await context.addCookies([{ name: "b0a_session", value: "active", url: BASE }]);
    await context.addInitScript(() => {
        window.__idbKeyReads = [];
        const get = IDBObjectStore.prototype.get;
        IDBObjectStore.prototype.get = function (key) {
            window.__idbKeyReads.push(String(key));
            return get.call(this, key);
        };
    });
    const page = await context.newPage();
    const loaded = new Set();
    for (const path of ["/create/toolbox/image", "/create/toolbox/video", "/create/tasks"]) {
        await page.goto(`${BASE}${path}`, { waitUntil: "networkidle" });
        await page.waitForTimeout(500);
        const scripts = await page.evaluate(() => performance.getEntriesByType("resource").map(entry => entry.name).filter(name => /\/create\/assets\/.*\.js$/.test(name)));
        for (const url of scripts) loaded.add(url);
    }
    a4.plugin_store_reads = await page.evaluate(() => [...new Set(window.__idbKeyReads)].filter(key => key.includes("plugin-store")));
    const markers = { "use-plugin-store": "yingce:plugin-store", "use-global-agent-store": "canvas:agent-panel-dock:v1", tldraw: "@tldraw/" };
    const scans = [];
    for (const url of loaded) {
        const text = await fetch(url).then(response => response.text());
        const hits = Object.entries(markers).filter(([, marker]) => text.includes(marker)).map(([name]) => name);
        scans.push({ file: url.split("/").at(-1), bytes: text.length, hits });
    }
    a4.forbidden_modules = { scanned_chunks: scans.length, hits: scans.filter(scan => scan.hits.length > 0) };
    await context.close();
}

function sanitizeHar(path, observed = []) {
    const har = JSON.parse(readFileSync(path, "utf8"));
    for (const entry of har.log.entries || []) {
        const url = new URL(entry.request.url);
        const matching = observed.filter(request => request.method === entry.request.method && request.path === url.pathname + url.search && request.started_at === Date.parse(entry.startedDateTime));
        entry._b0a_source = matching.length === 1 ? matching[0].source : "unclassified";
        if (matching.length === 1) entry._resourceType = matching[0].resource_type;
        delete entry.request.cookies;
        delete entry.response.cookies;
        delete entry.serverIPAddress;
        delete entry.connection;
        entry.request.headers = (entry.request.headers || []).filter((header) => !/^(cookie|authorization|set-cookie)$/i.test(header.name));
        entry.response.headers = (entry.response.headers || []).filter((header) => !/^(set-cookie)$/i.test(header.name));
    }
    writeFileSync(path, `${JSON.stringify(har, null, 2)}\n`, "utf8");
}

sanitizeHar(harPath, a4.requests);

// Count explicitly attributed requests, never aggregate manual fetch into UI.
{
    a4.coverage = classifyRequests(a4.requests);
    const har = JSON.parse(readFileSync(harPath, 'utf8'));
    a4.har_entry_count = har.log.entries.length;
    a4.har_range = harRangeCounts(har);
    a4.sensitive_header_scan = har.log.entries.some(e => (e.request.headers || []).some(h => /^(cookie|authorization)$/i.test(h.name)));
}

// ---------- A6: browser transport contract ----------
const a6HarPath = join(OUT, "har", "A6-transport.har");
const a6 = { generated_at: new Date().toISOString(), sse: {}, assets: {}, ui_convergence: { status: "NOT_RUN", reason: "Actual slice UI convergence requires independent assertions; transport probes do not establish it" }, session_invalidation: {}, upload_range: {}, error_dto: {} };
{
    // Only A6 needs service workers blocked; A1/A4 keep the default so their HAR stays comparable to earlier runs.
    const context = await newContext(browser, { serviceWorkers: "block", recordHar: { path: a6HarPath, content: "embed", mode: "full" } });
    await context.addCookies([{ name: "b0a_session", value: "active", url: BASE }]);
    const page = await context.newPage();
    await page.goto(`${BASE}/create/tasks`, { waitUntil: "networkidle" });

    a6.sse = await page.evaluate(async () => {
        async function readStream(url, abortAfterFirstChunk = false) {
            const controller = new AbortController();
            const response = await fetch(url, { headers: { Accept: "text/event-stream" }, signal: controller.signal });
            const reader = response.body.getReader();
            const decoder = new TextDecoder();
            let text = "";
            let chunks = 0;
            try {
                for (;;) {
                    const { done, value } = await reader.read();
                    if (done) break;
                    chunks += 1;
                    text += decoder.decode(value, { stream: true });
                    if (abortAfterFirstChunk && chunks === 1) {
                        controller.abort();
                        break;
                    }
                }
            } catch (error) {
                if (error.name !== "AbortError") throw error;
            }
            const events = [...text.matchAll(/id: (\d+)\nevent: ([a-z]+)\ndata: (.*)\n/g)].map((match) => ({ id: Number(match[1]), event: match[2], data: JSON.parse(match[3]) }));
            return { status: response.status, contentType: response.headers.get("content-type") || "", heartbeat: text.includes(": b0a heartbeat"), events, text };
        }
        const first = await readStream("/api/tasks/22222222-2222-4222-8222-222222222222/text-events");
        const resumed = await readStream("/api/tasks/22222222-2222-4222-8222-222222222222/text-events?after=2");
        const aborted = await readStream("/api/tasks/22222222-2222-4222-8222-222222222222/text-events", true);
        const afterAbort = await readStream("/api/tasks/22222222-2222-4222-8222-222222222222/text-events?after=1");
        return {
            first: { status: first.status, contentType: first.contentType, heartbeat: first.heartbeat, ids: first.events.map((event) => event.id), events: first.events.map((event) => event.event) },
            resumed: { ids: resumed.events.map((event) => event.id), minId: Math.min(...resumed.events.map((event) => event.id)) },
            aborted: { ids: aborted.events.map((event) => event.id) },
            afterAbort: { ids: afterAbort.events.map((event) => event.id) },
        };
    });
    a6.sse.pass =
        a6.sse.first.status === 200 &&
        a6.sse.first.contentType.includes("text/event-stream") &&
        a6.sse.first.heartbeat &&
        a6.sse.first.ids.join(",") === "1,2,3,4" &&
        a6.sse.first.events.join(",") === "delta,progress,delta,terminal" &&
        a6.sse.resumed.minId === 3 &&
        a6.sse.afterAbort.ids.every((id) => id > 1);

    // F-05 page-level: the slice itself must show convergence; a client-API probe is not page DOM evidence.
    const pageStreamRequests = [];
    page.on("request", (request) => {
        const pathname = new URL(request.url()).pathname;
        if (/\/api\/tasks\/[^/]+\/(text-events|text-deltas)$/.test(pathname)) pageStreamRequests.push(pathname);
    });
    await page.goto(`${BASE}/create/tasks`, { waitUntil: "networkidle" });
    a6.ui_convergence = {
        status: pageStreamRequests.length ? "FAIL" : "NOT_RUN",
        layer: "actual task-center page",
        streamRequests: pageStreamRequests,
        pageHookPresent: await page.evaluate(() => typeof window.b0aWaitForTask === "function"),
        reason: pageStreamRequests.length
            ? "page opened an SSE stream but the DOM has no duplicate/out-of-order convergence assertion"
            : "slice task-center page never opens an SSE stream, so there is no page-level convergence surface",
    };
    a6.page_timeout = { status: "NOT_RUN", layer: "actual task-center page", reason: "no page-level stalled-stream surface; client deadline evidence cannot replace page DOM evidence" };
    a6.page_offline = { status: "NOT_RUN", layer: "actual task-center page", reason: "no page-level offline convergence surface in the slice" };

    a6.assets = await page.evaluate(async () => {
        const list = await fetch("/api/tasks/11111111-1111-4111-8111-111111111111/assets").then((response) => response.json());
        const url = list.data.items[0].url;
        const first = await fetch(url);
        const type = first.headers.get("content-type") || "";
        const bytes = (await first.arrayBuffer()).byteLength;
        const read1 = await fetch("/api/resources/access", { method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify([{ resourceId: "res-b0a-image", purpose: "display", variant: "original" }]) }).then((response) => response.json());
        const access1 = read1.data.items[0].access;
        const ttl = Date.parse(access1.expiresAt) - Date.now();
        if (!Number.isFinite(ttl) || ttl < 0 || ttl > 6000) return {
            status: "NOT_RUN", pass: false, reason: "Fixture needs an expiring URL with TTL <= 2000ms; current Mock cannot simulate expiry",
            assetStatus: first.status, assetContentType: type, assetBytes: bytes,
        };
        const oldBefore = await fetch(access1.url);
        await new Promise(resolve => setTimeout(resolve, ttl + 100));
        const oldAfter = await fetch(access1.url);
        const read2 = await fetch("/api/resources/access", { method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify([{ resourceId: "res-b0a-image", purpose: "display", variant: "original" }]) }).then(response => response.json());
        const access2 = read2.data.items[0].access;
        const fresh = await fetch(access2.url);
        const freshBytes = (await fresh.arrayBuffer()).byteLength;
        const pass = oldBefore.status === 200 && [403, 404, 410].includes(oldAfter.status) &&
            fresh.status === 200 && freshBytes > 0 && access1.url !== access2.url &&
            Date.parse(access2.issuedAt) > Date.parse(access1.issuedAt) &&
            Date.parse(access2.expiresAt) > Date.parse(access1.expiresAt) && Date.parse(access2.expiresAt) > Date.now();
        return { status: pass ? "PASS" : "FAIL", pass, access1, access2,
            oldBefore: oldBefore.status, oldAfter: oldAfter.status, fresh: fresh.status, freshBytes };
    });

    // Does the upstream UI expose upload controls that B1a would have to disable?
    a6.upload_controls = [];
    const unintendedTransfers = [];
    page.on("request", request => {
        if ((request.method() === "POST" && new URL(request.url()).pathname === "/api/resources") || request.headers().range || request.url().endsWith("disabled-video.mp4")) unintendedTransfers.push({ method: request.method(), path: new URL(request.url()).pathname });
    });
    a6.video_sources = [];
    for (const [path, name] of [
        ["/create/toolbox/image", "image-workbench"],
        ["/create/toolbox/video", "video-workbench"],
    ]) {
        await page.goto(BASE + path, { waitUntil: "networkidle" });
        a6.video_sources.push({ page: name, sources: await page.locator("video[src]").evaluateAll(nodes => nodes.map(node => node.getAttribute("src")).filter(Boolean)) });
        await page.evaluate(() => {
            const transfer = new DataTransfer();
            transfer.items.add(new File(["B0A synthetic fixture"], "b0a.png", { type: "image/png" }));
            for (const input of document.querySelectorAll('input[type="file"]')) {
                input.files = transfer.files;
                input.dispatchEvent(new Event("change", { bubbles: true }));
            }
            for (const zone of document.querySelectorAll(".wb-ref-row")) zone.dispatchEvent(new DragEvent("drop", { bubbles: true, cancelable: true, dataTransfer: transfer }));
        });
        await page.waitForTimeout(100);
        const controls = page.locator("button").filter({ hasText: /上传/ });
        const count = await controls.count();
        for (let index = 0; index < count; index++) {
            const control = controls.nth(index);
            a6.upload_controls.push({
                page: name,
                label: summarize(await control.innerText(), 40),
                disabled: await control.isDisabled(),
                aria_disabled: await control.getAttribute("aria-disabled"),
            });
        }
    }

    await page.goto(`${BASE}/create/tasks`, { waitUntil: "networkidle" });
    await page.getByText("B0A disabled video fixture", { exact: true }).first().click();
    a6.video_sources.push({ page: "task-video-detail", sources: await page.locator("video[src]").evaluateAll(nodes => nodes.map(node => node.getAttribute("src")).filter(Boolean)) });
    await page.waitForTimeout(200);
    a6.ui_transfer_gate = { requests: [...unintendedTransfers], pass: unintendedTransfers.length === 0 && a6.video_sources.every(item => item.sources.length === 0) };
    a6.upload_range = await page.evaluate(async () => {
        const negative = await fetch("/api/resources", { method: "POST", headers: { "x-b0a-evidence-source": "contract" }, body: new FormData() });
        const negativeBody = await negative.json().catch(() => null);
        const range = await fetch("/create/mock-assets/res-b0a-image.png", { headers: { Range: "bytes=0-15", "x-b0a-evidence-source": "contract" } });
        return {
            uploadNegativeStatus: negative.status,
            uploadNegativeReason: negativeBody?.reason,
            rangeNegativeStatus: range.status,
            rangeNegativeReason: (await range.json()).reason,
            rangeContentLength: range.headers.get("content-length") || "",
        };
    });

    a6.upload_range.pass = a6.upload_range.uploadNegativeStatus === 403 && a6.upload_range.rangeNegativeStatus === 403 && a6.upload_range.rangeNegativeReason === "range_disabled_b0a";

    a6.error_dto = await page.evaluate(async () => {
        const response = await fetch("/api/b0a-not-mocked");
        const type = response.headers.get("content-type") || "";
        const body = await response.json().catch(() => null);
        return { status: response.status, contentType: type, code: body?.code, reason: body?.reason, isJson: type.includes("application/json") };
    });
    a6.error_dto.pass = a6.error_dto.status === 404 && a6.error_dto.isJson && a6.error_dto.code === 404;

    const taskFailure = /\/api\/tasks(\?.*)?$/;
    await page.route(taskFailure, route => route.fulfill({ status: 503, contentType: "application/json", body: JSON.stringify({ code: 503, msg: "B0A fixture unavailable", data: null }) }));
    await page.goto(`${BASE}/create/tasks`, { waitUntil: "networkidle" });
    const errorVisible = await page.getByText("B0A fixture unavailable", { exact: true }).first().isVisible();
    a6.page_error = { status: errorVisible ? "PASS" : "FAIL", errorVisible, layer: "actual task-center UI" };
    await page.unroute(taskFailure);
    await page.reload({ waitUntil: "networkidle" });
    a6.page_error.recovered = await page.getByText("B0A retry candidate", { exact: true }).first().isVisible();

    // Session invalidation: same tab switches to an expired cookie.
    await context.addCookies([{ name: "b0a_session", value: "expired", url: BASE }]);
    a6.session_invalidation = await page.evaluate(async () => {
        const response = await fetch("/api/tasks/11111111-1111-4111-8111-111111111111/assets");
        const body = await response.json().catch(() => null);
        return { status: response.status, reason: body?.reason };
    });
    a6.session_invalidation.pass = a6.session_invalidation.status === 401 && a6.session_invalidation.reason === "session_expired";
    await context.close();
}

sanitizeHar(a6HarPath);
await browser.close();

a6.upload_controls_pass = a6.upload_controls.length >= 2 && a6.upload_controls.every(control => control.disabled);
// B0-A transport: the eight required checks decide A6 alone. F-05 belongs to B1a and never gates it.
const required = [
    ["sse", a6.sse.pass],
    ["assets", a6.assets.pass],
    ["upload_range", a6.upload_range.pass],
    ["session_invalidation", a6.session_invalidation.pass],
    ["error_dto", a6.error_dto.pass],
    ["upload_controls", a6.upload_controls_pass],
    ["page_error", a6.page_error.status],
    ["page_hook_absent", a6.ui_convergence.pageHookPresent === false],
];
const f05Checks = [a6.ui_convergence.status, a6.page_timeout.status, a6.page_offline.status];
a6.checks = Object.fromEntries(required.map(([name, value]) => [name, value === "PASS" ? true : value === "FAIL" ? false : value]));
a6.f05 = aggregateChecks(f05Checks);
a6.status = gateStatus(Object.values(a6.checks));

// A4: every item is derived from captured pages, classification, sources and module evidence.
const a4Pages = Array.isArray(a4.pages) ? a4.pages : [];
const a4Requests = Array.isArray(a4.requests) ? a4.requests : [];
const coverageRows = Object.values(a4.coverage || {});
const sumBy = (row, field) => row[field].legacy + row[field].v1_1;
const totalBy = field => coverageRows.reduce((sum, row) => sum + sumBy(row, field), 0);
const uiTotal = totalBy("ui");
const contractTotal = totalBy("contract");
const unclassifiedTotal = totalBy("unclassified");
const countFor = (name, field) => {
    const row = coverageRows.find(item => item.name === name);
    return row ? sumBy(row, field) : 0;
};
a4.gaps = [
    { item: "quote-ui", observed: countFor("quote", "ui"), note: "B0-A: no UI quote; target Quote Mock is verified separately" },
    { item: "cancel-ui", observed: countFor("task_cancel", "ui"), note: "B0-A: no cancel UI; contract probe only" },
    { item: "task-create", observed: countFor("task_create", "ui"), note: "upstream still posts legacy /api/workbench/tasks" },
    { item: "resource-access", observed: countFor("resources_access", "contract"), note: "contract probe only" },
];
a4.checks = {
    three_pages: a4Pages.length === 3 && a4Pages.every(item => item.rendered === true && item.landed === item.path),
    legacy_classified: coverageRows.length >= 16 && unclassifiedTotal === 0,
    ui_contract_separated: uiTotal > 0 && contractTotal > 0 && a4Requests.every(item => item.source === "ui" || item.source === "contract"),
    no_forbidden_requests: a4Requests.every(item => !/^\/api\/(plugins|agent|canvas)(\/|$)/.test(item.path)),
    no_forbidden_modules: Boolean(a4.forbidden_modules) && a4.forbidden_modules.scanned_chunks > 0 && a4.forbidden_modules.hits.length === 0,
    no_plugin_store_reads: Array.isArray(a4.plugin_store_reads) && a4.plugin_store_reads.length === 0,
    gaps_registered: a4.gaps.length === 4 && a4.gaps.every(gap => Number.isFinite(gap.observed)),
    raw_counts_reproducible: a4.har_entry_count === a4Requests.length && a4.har_entry_count > 0 && uiTotal + contractTotal > 0 && unclassifiedTotal === 0,
};
a4.status = gateStatus(Object.values(a4.checks));
const f05 = { status: a6.f05, checks: { ui_convergence: a6.ui_convergence.status, page_timeout: a6.page_timeout.status, page_offline: a6.page_offline.status }, note: "F-05 page-level SSE convergence belongs to B1a; recorded, not gating B0-A" };
const report = { generated_at: new Date().toISOString(), gate_revision: "CREATE-003", contract: "2026-11-10 approved stage split", a4_status: a4.status, a6_b0a_transport_status: a6.status, f05_b1a_status: f05.status, exit_code: a4.status === "PASS" && a6.status === "PASS" ? 0 : 1, a1, a4, a6, f05_b1a: f05, external_requests_blocked: [...new Set(blocked)] };
writeFileSync(join(OUT, "results", "A1-routing-session.json"), `${JSON.stringify(a1, null, 2)}\n`, "utf8");
writeFileSync(join(OUT, "results", "A4-har-coverage.json"), `${JSON.stringify(a4, null, 2)}\n`, "utf8");
writeFileSync(join(OUT, "results", "A6-transport.json"), `${JSON.stringify(a6, null, 2)}\n`, "utf8");
writeFileSync(join(OUT, "logs", "browser-external-blocked.json"), `${JSON.stringify([...new Set(blocked)], null, 2)}\n`, "utf8");
writeFileSync(join(OUT, "results", "A1A4A6-summary.json"), `${JSON.stringify(report, null, 2)}\n`, "utf8");

const line = (name, ok) => `${ok ? "PASS" : "FAIL"} ${name}`;
console.log(line("A1 routing", a1.routing.every((item) => item.pass)));
console.log(line("A1 reload", a1.reload.every((item) => item.pass)));
console.log(line("A1 static", a1.static.pass));
console.log(line("A1 fallback", a1.fallback.pass));
console.log(line("A1 sessions", a1.sessions.every((item) => item.pass)));
console.log(line("A6 sse", a6.sse.pass));
console.log(a6.assets.status, "A6 assets");
console.log(line("A6 error dto", a6.error_dto.pass));
console.log(line("A6 session invalidation", a6.session_invalidation.pass));
console.log("A4 coverage", JSON.stringify(a4.coverage));
console.log("A4 forbidden chunks (legacy name scan)", JSON.stringify(a4.forbidden_chunks));
console.log("A4 gaps", JSON.stringify(a4.gaps));
console.log("A4 plugin store reads", JSON.stringify(a4.plugin_store_reads));
console.log("A4 forbidden modules", JSON.stringify(a4.forbidden_modules));
console.log(`A4 ${a4.status} ${JSON.stringify(a4.checks)}`);
console.log(`A6-B0A-transport ${a6.status} ${JSON.stringify(a6.checks)}`);
console.log(`F05-B1a ${f05.status} ${JSON.stringify(f05.checks)}`);
console.log("external blocked", JSON.stringify([...new Set(blocked)].slice(0, 10)));
console.log(`exit ${report.exit_code}`);

process.exitCode = report.exit_code;
