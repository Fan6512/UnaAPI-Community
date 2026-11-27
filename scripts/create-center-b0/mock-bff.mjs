#!/usr/bin/env node
// B0-A one-shot Mock BFF: static slice host + deterministic API fixtures + SSE.
// Scope: browser transport contract only. No Business API, media service, NewAPI,
// object storage, supplier or production credential is contacted.
//
// Usage:
//   node scripts/create-center-b0/mock-bff.mjs --dist <slice-dist> --port 4173 --log <requests.jsonl>
//
// Contract checks: node scripts/create-center-b0/mock-bff.mjs --self-test true --port 4191 --log <new-log-path>
// Session state is selected by cookie b0a_session=active|anonymous|expired|logged_out|banned.

import { createServer } from "node:http";
import { createHash, randomUUID } from "node:crypto";
import { createReadStream, appendFileSync, existsSync, statSync } from "node:fs";
import { extname, join, normalize, resolve } from "node:path";

const args = Object.fromEntries(
    process.argv.slice(2).reduce((acc, item, index, list) => {
        if (item.startsWith("--")) acc.push([item.slice(2), list[index + 1]]);
        return acc;
    }, []),
);
const DIST = resolve(args.dist || "");
const PORT = Number(args.port || 4173);
const LOG = resolve(args.log || "b0a-requests.jsonl");

if (!args["self-test"] && !existsSync(join(DIST, "index.html"))) {
    console.error(`slice dist not found: ${DIST}`);
    process.exit(2);
}

const NOW = () => new Date().toISOString();
const USER_ID = "u-b0a-0001";
// 3s TTL / 1.5s refresh keeps the expiry assertion deterministic without a 200ms race window.
const ACCESS_TTL_MS = Number(process.env.B0A_ACCESS_TTL_MS || 3000);
const ACCESS_REFRESH_MS = Math.floor(ACCESS_TTL_MS / 2);
let accessRevision = 0;
const accessUrls = new Map();
const FIXTURE_IMAGE = Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aB9sAAAAASUVORK5CYII=", "base64");

const FEATURES = {
    b0aUploadEnabled: false,
    b0aVideoPreviewEnabled: false,
    welcomeEnabled: false,
    shortDramaEnabled: false,
    taskCenterEnabled: true,
    creditsEnabled: false, // B1a must not depend on creditsEnabled.
    customChannelsEnabled: false,
    frontendModelsEnabled: false,
    pluginCenterEnabled: false,
    systemPluginsVisibleToUsers: false,
    inspirationSourcesVisible: false,
    imageWorkbenchEnabled: true,
    videoWorkbenchEnabled: true,
    ecommerceEnabled: false,
    ecommerceVideoEnabled: false,
};

const USER = {
    id: USER_ID,
    username: "b0a_active",
    email: "b0a@example.invalid",
    displayName: "B0A Active",
    role: "user",
    status: "active",
    createdAt: "2026-11-09T00:00:00Z",
    updatedAt: "2026-11-09T00:00:00Z",
};

const TASKS = [
    {
        id: "11111111-1111-4111-8111-111111111111",
        type: "image",
        status: "succeeded",
        progress: 100,
        stage: "completed",
        prompt: "B0A mock image task",
        model: "mock-image-1",
        resultState: "READY",
        outputs: [{ outputIndex: 0, mediaType: "image", materializedAssetId: "res-b0a-image" }],
        billing: { amountMicrocredits: 10000, reservedMicrocredits: 10000, chargedMicrocredits: 10000, refundedMicrocredits: 0, status: "settled" },
        attempts: 1,
        createdAt: "2026-11-09T09:00:00Z",
        updatedAt: "2026-11-09T09:00:05Z",
    },
    {
        id: "22222222-2222-4222-8222-222222222222",
        type: "video",
        status: "running",
        progress: 40,
        stage: "provider_running",
        prompt: "B0A mock video task",
        model: "mock-video-1",
        resultState: "PENDING_MATERIALIZATION",
        billing: { amountMicrocredits: 200000, reservedMicrocredits: 200000, refundedMicrocredits: 0, status: "reserved" },
        attempts: 1,
        createdAt: "2026-11-09T09:10:00Z",
        updatedAt: "2026-11-09T09:10:20Z",
    },
    {
        id: "33333333-3333-4333-8333-333333333333",
        type: "image",
        status: "failed",
        progress: 100,
        stage: "provider_failed",
        prompt: "B0A retry candidate",
        model: "mock-image-1",
        errorCode: "provider_failed",
        error: "mock provider failed",
        resultState: "FAILED_RETRYABLE",
        canRecoverMedia: false,
        billing: { amountMicrocredits: 10000, reservedMicrocredits: 10000, refundedMicrocredits: 10000, status: "refunded" },
        attempts: 1,
        createdAt: "2026-11-09T08:00:00Z",
        updatedAt: "2026-11-09T08:00:10Z",
    },
    {
        id: "44444444-4444-4444-8444-444444444444",
        type: "video",
        status: "failed",
        progress: 100,
        stage: "upload_failed",
        mediaStage: "upload",
        prompt: "B0A recover-media candidate",
        model: "mock-video-1",
        errorCode: "media_upload_failed",
        error: "mock upload failed",
        resultState: "FAILED_RETRYABLE",
        canRecoverMedia: true,
        billing: { amountMicrocredits: 200000, reservedMicrocredits: 200000, refundedMicrocredits: 0, status: "uncertain" },
        attempts: 1,
        createdAt: "2026-11-09T08:05:00Z",
        updatedAt: "2026-11-09T08:05:30Z",
    },
];

TASKS.push({
    ...TASKS[0],
    id: "66666666-6666-4666-8666-666666666666",
    type: "video",
    prompt: "B0A disabled video fixture",
    previewKind: "video",
    previewUrl: "/create/mock-assets/disabled-video.mp4",
    outputs: [{ outputIndex: 0, mediaType: "video", url: "/create/mock-assets/disabled-video.mp4", materializedAssetId: "res-b0a-video" }],
});

const CATALOG = {
    source: "system",
    channels: [
        {
            id: "ch-b0a",
            name: "b0a-mock",
            displayName: "B0A Mock Channel",
            sortOrder: 1,
            models: [
                {
                    id: "cm-b0a-image",
                    modelKey: "mock-image-1",
                    displayName: "Mock Image 1",
                    icon: "image",
                    capability: "image",
                    priceTiers: [],
                    pricingMode: "fixed_request",
                    priceLabel: "CNY 0.0100",
                    available: true,
                },
                {
                    id: "cm-b0a-video",
                    modelKey: "mock-video-1",
                    displayName: "Mock Video 1",
                    icon: "video",
                    capability: "video",
                    priceTiers: [],
                    pricingMode: "per_second",
                    priceLabel: "CNY 0.0200",
                    available: true,
                },
            ],
        },
    ],
};

function log(entry) {
    appendFileSync(LOG, `${JSON.stringify({ ts: NOW(), ...entry })}\n`, "utf8");
}

function envelope(data) {
    return JSON.stringify({ code: 0, data, msg: "" });
}

function send(res, status, body, headers = {}) {
    const payload = typeof body === "string" ? body : JSON.stringify(body);
    res.writeHead(status, {
        "content-type": "application/json; charset=utf-8",
        "cache-control": "no-store",
        ...headers,
    });
    res.end(payload);
}

function sendError(res, status, reason, msg) {
    send(res, status, { code: status, reason, msg, data: null });
}

function sessionState(req) {
    const cookie = req.headers.cookie || "";
    const match = cookie.match(/(?:^|;\s*)b0a_session=([^;]+)/);
    return match ? decodeURIComponent(match[1]) : "anonymous";
}

function currentUser(state) {
    if (state === "active" || state === "banned") return state === "banned" ? { ...USER, status: "disabled" } : USER;
    return null;
}

function sessionPayload(state) {
    const user = currentUser(state);
    return {
        user,
        runtimeLimits: { activeTaskLimit: 2, resourceUploadMB: 0, recycleBinRetentionDays: 7, storedFileGB: 1 },
        drawingEngine: { defaultEngine: "excalidraw" },
        features: FEATURES,
        referralAvailable: false,
        userGroup: null,
    };
}

const MIME = {
    ".html": "text/html; charset=utf-8",
    ".js": "text/javascript; charset=utf-8",
    ".mjs": "text/javascript; charset=utf-8",
    ".css": "text/css; charset=utf-8",
    ".json": "application/json; charset=utf-8",
    ".svg": "image/svg+xml",
    ".png": "image/png",
    ".jpg": "image/jpeg",
    ".jpeg": "image/jpeg",
    ".webp": "image/webp",
    ".gif": "image/gif",
    ".woff": "font/woff",
    ".woff2": "font/woff2",
    ".ttf": "font/ttf",
    ".otf": "font/otf",
    ".mp4": "video/mp4",
    ".webm": "video/webm",
    ".wasm": "application/wasm",
    ".ico": "image/x-icon",
};

function serveStatic(req, res, pathname) {
    const relative = pathname.replace(/^\/create\/?/, "");
    const target = normalize(join(DIST, relative));
    if (!target.startsWith(normalize(DIST))) return sendError(res, 403, "path_escape", "path escape");
    let file = target;
    if (!relative || relative.endsWith("/")) file = join(DIST, "index.html");
    if (existsSync(file) && statSync(file).isFile()) {
        const type = MIME[extname(file).toLowerCase()] || "application/octet-stream";
        res.writeHead(200, { "content-type": type, "cache-control": "no-store" });
        createReadStream(file).pipe(res);
        return;
    }
    // SPA fallback only for extension-less navigation requests; never for /api/*.
    if (!extname(relative)) {
        const fallback = join(DIST, "index.html");
        if (!existsSync(fallback)) return sendError(res, 404, "static_not_found", `not found: ${pathname}`);
        res.writeHead(200, { "content-type": MIME[".html"], "cache-control": "no-store" });
        createReadStream(fallback).on("error", () => res.destroy()).pipe(res);
        return;
    }
    sendError(res, 404, "static_not_found", `not found: ${pathname}`);
}

function sseHeaders(res) {
    res.writeHead(200, {
        "content-type": "text/event-stream; charset=utf-8",
        "cache-control": "no-store",
        connection: "keep-alive",
        "x-accel-buffering": "no",
    });
}

function sseWrite(res, id, event, data) {
    if (id !== undefined) res.write(`id: ${id}\n`);
    res.write(`event: ${event}\n`);
    res.write(`data: ${JSON.stringify(data)}\n\n`);
}

function handleSse(req, res, taskId, after) {
    if (taskId === "b0a-error") return sendError(res, 503, "fixture_unavailable", "B0A fixture unavailable");
    if (taskId === "b0a-stall") {
        sseHeaders(res);
        res.write(": deterministic stalled stream\n\n");
        return;
    }
    sseHeaders(res);
    const start = Number(after || 0);
    res.write(": b0a heartbeat\n\n");
    if (taskId === "b0a-reorder") {
        if (!start) {
            sseWrite(res, 1, "delta", { sequence: 1, content: "A" });
        } else {
            sseWrite(res, 3, "delta", { sequence: 3, content: "C" });
            sseWrite(res, 3, "delta", { sequence: 3, content: "DUPLICATE" });
            sseWrite(res, 2, "delta", { sequence: 2, content: "B" });
            sseWrite(res, 4, "terminal", { finalText: "ABC" });
        }
        return res.end();
    }
    const events = [
        { id: 1, event: "delta", data: { sequence: 1, content: "B0A " } },
        { id: 2, event: "progress", data: { status: "running", stage: "provider_running", progress: 60 } },
        { id: 3, event: "delta", data: { sequence: 3, content: "SSE PASS" } },
        { id: 4, event: "terminal", data: { finalText: "B0A SSE PASS" } },
    ].filter((item) => item.id > start);
    let index = 0;
    const timer = setInterval(() => {
        if (index >= events.length) {
            clearInterval(timer);
            res.end();
            return;
        }
        const item = events[index++];
        sseWrite(res, item.id, item.event, item.data);
    }, 120);
    req.on("close", () => clearInterval(timer));
    log({ method: req.method, path: `/api/tasks/${taskId}/text-events`, status: 200, sse: true, resumeAfter: start });
}

// Isolated CNY protocol fixture. Only the fixed prompt-only schema is supported.
// No successful task creation, accounting, identity provisioning or supplier execution.
const quoteFixtures = new Map();
async function handleQuoteFixture(req, res, url) {
    const quotePath = /^\/api\/create\/v1\/models\/([^/]+)\/quote$/.exec(url.pathname);
    const taskPath = url.pathname === "/api/create/v1/tasks";
    if (!quotePath && !taskPath) return sendError(res, 404, "fixture_not_found", "unsupported fixture route");
    if (req.method !== "POST") return sendError(res, 405, "method_not_allowed", "POST required");
    if (sessionState(req) !== "active") return sendError(res, 401, "session_expired", "synthetic active session required");
    if (!req.headers["content-type"]?.startsWith("application/json")) return sendError(res, 415, "invalid_content_type", "JSON required");
    let text = "";
    let body;
    try {
        for await (const chunk of req) {
            text += chunk;
            if (Buffer.byteLength(text) > 8192) return sendError(res, 413, "fixture_body_limit", "fixture body too large");
        }
        body = JSON.parse(text);
    } catch {
        return sendError(res, 400, "invalid_json", "invalid JSON");
    }
    if (!body || typeof body !== "object" || Array.isArray(body)) return sendError(res, 400, "invalid_dto", "object required");
    const allowed = quotePath ? ["parameters"] : ["model_id", "quote_id", "parameters"];
    if (Object.keys(body).some(key => !allowed.includes(key))) return sendError(res, 400, "invalid_dto", "unknown fixture field");
    if (!body.parameters || Object.keys(body.parameters).length !== 1 || body.parameters.prompt !== "B0 CNY fixture") {
        return sendError(res, 400, "invalid_parameters", "only fixed fixture prompt schema supported");
    }
    if (quotePath) {
        if (quotePath[1] !== "b0-cny-image") return sendError(res, 404, "model_not_found", "fixture model only");
        const issued = Date.now();
        const quote = {
            quote_id: randomUUID().replaceAll("-", ""), model_id: "b0-cny-image", currency: "CNY", unit: "per_image",
            unit_price: "0.5000", estimated_min: "0.5000", estimated_max: "0.5000",
            price_snapshot_id: "a".repeat(64), source_pricing_revision_id: "b".repeat(32),
            parameter_schema_version: "b0-fixed-prompt-v1", canonicalization_version: "RFC8785-JCS-v1",
            parameters_sha256: createHash("sha256").update(JSON.stringify({ prompt: "B0 CNY fixture" })).digest("hex"),
            issued_at: new Date(issued).toISOString(), expires_at: new Date(issued + 300000).toISOString(),
        };
        quoteFixtures.set(quote.quote_id, quote);
        return send(res, 200, quote);
    }
    if (!req.headers["idempotency-key"]) return sendError(res, 400, "idempotency_key_required", "Idempotency-Key required");
    const quote = quoteFixtures.get(body.quote_id);
    if (!quote || quote.model_id !== body.model_id || Date.parse(quote.expires_at) <= Date.now()) {
        return sendError(res, 409, "invalid_quote", "no valid fixture Quote");
    }
    return sendError(res, 501, "fixture_execution_disabled", "valid Quote recognized; task execution outside this protocol fixture");
}

function handleApi(req, res, url) {
    if (url.pathname.startsWith("/api/create/v1/")) return handleQuoteFixture(req, res, url);
    const pathname = url.pathname.replace(/^\/api/, "") || "/";
    const state = sessionState(req);

    // Public/BFF bootstrap endpoints stay reachable even when the session is expired or banned;
    // only user-scoped endpoints below are rejected. Blocking these would distort the UI state.
    if (req.method === "GET" && pathname === "/auth/session") {
        if (state === "expired") return sendError(res, 401, "session_expired", "session expired");
        if (state === "banned") return sendError(res, 403, "account_banned", "account banned");
        return send(res, 200, envelope(sessionPayload(state)));
    }
    if (req.method === "POST" && pathname === "/auth/logout") {
        return send(res, 200, envelope({ ok: true }), { "set-cookie": "b0a_session=logged_out; Path=/; HttpOnly; SameSite=Lax" });
    }
    if (req.method === "GET" && pathname === "/auth/settings") {
        return send(res, 200, envelope({ loginMode: "page", registerEnabled: false, emailLoginEnabled: true }));
    }
    if (req.method === "GET" && pathname === "/features") {
        return send(res, 200, envelope({ features: FEATURES }));
    }
    if (req.method === "GET" && pathname === "/public/appearance") {
        return send(res, 200, envelope({ appearance: { schemaVersion: 10, brandName: "UNAAPI", brandSlug: "unaapi", seoTitle: "UNAAPI 创作中心", logoUrl: "/create/mock-assets/res-b0a-image.png", darkLogoUrl: "/create/mock-assets/res-b0a-image.png" } }));
    }
    if (req.method === "GET" && pathname === "/announcements") {
        return send(res, 200, envelope({ announcements: [], unreadCount: 0 }));
    }
    if (req.method === "GET" && pathname === "/banner-announcements") {
        return send(res, 200, envelope({ announcements: [], unreadCount: 0, banners: [] }));
    }
    if (req.method === "GET" && pathname === "/plugins/status") {
        return send(res, 200, envelope({ statuses: {}, states: {} }));
    }
    if (state === "expired") {
        return sendError(res, 401, "session_expired", "session expired");
    }
    if (state === "banned") {
        return sendError(res, 403, "account_banned", "account banned");
    }
    if (state === "anonymous" || state === "logged_out") {
        return sendError(res, 401, "login_required", "login required");
    }
    if (req.method === "GET" && pathname === "/workbench/tools") {
        return send(res, 200, envelope({ tools: [] }));
    }
    if (req.method === "GET" && pathname === "/workbench/tasks") {
        return send(res, 200, envelope([]));
    }
    if (req.method === "POST" && pathname === "/workbench/tasks") {
        return send(res, 200, envelope({ ...TASKS[0], id: "55555555-5555-4555-8555-555555555555", status: "queued", progress: 0, stage: "queued" }));
    }
    if (req.method === "GET" && pathname === "/model-catalog") {
        return send(res, 200, envelope(CATALOG));
    }
    if (req.method === "POST" && /^\/models\/[^/]+\/quote$/.test(pathname)) {
        return send(res, 200, envelope({ quote: { logicalModelId: decodeURIComponent(pathname.split("/")[2]), billingMode: "fixed_request", quantity: 1, amountMicrocredits: 10000, estimated: false } }));
    }
    if (req.method === "POST" && pathname === "/model-catalog/quote") {
        return send(res, 200, envelope({ quote: { logicalModelId: "cm-b0a-image", billingMode: "fixed_request", quantity: 1, amountMicrocredits: 10000, estimated: false } }));
    }
    if (req.method === "GET" && pathname === "/tasks") {
        return send(res, 200, envelope(TASKS));
    }
    if (req.method === "POST" && pathname === "/tasks") {
        return send(res, 200, envelope({ ...TASKS[0], id: "33333333-3333-4333-8333-333333333333", status: "queued", progress: 0, stage: "queued" }));
    }
    const taskMatch = pathname.match(/^\/tasks\/([^/]+)$/);
    if (req.method === "GET" && taskMatch) {
        const task = TASKS.find((item) => item.id === decodeURIComponent(taskMatch[1])) || TASKS[0];
        return send(res, 200, envelope(task));
    }
    const actionMatch = pathname.match(/^\/tasks\/([^/]+)\/(cancel|retry|recover-media)$/);
    if (req.method === "POST" && actionMatch) {
        const task = TASKS.find((item) => item.id === decodeURIComponent(actionMatch[1])) || TASKS[0];
        const action = actionMatch[2];
        const next = action === "cancel" ? { ...task, status: "cancelled" } : action === "retry" ? { ...task, id: "44444444-4444-4444-8444-444444444444", status: "queued", retryOf: task.id } : { ...task, resultState: "READY" };
        return send(res, 200, envelope(next));
    }
    const sseMatch = pathname.match(/^\/tasks\/([^/]+)\/text-events$/);
    if (req.method === "GET" && sseMatch) {
        return handleSse(req, res, decodeURIComponent(sseMatch[1]), url.searchParams.get("after"));
    }
    if (req.method === "GET" && /^\/tasks\/[^/]+\/logs$/.test(pathname)) {
        return send(res, 200, envelope([]));
    }
    if (req.method === "GET" && /^\/tasks\/[^/]+\/assets$/.test(pathname)) {
        const taskId = decodeURIComponent(pathname.split("/")[2]);
        return send(res, 200, envelope({ items: [{ resourceId: "res-b0a-image", taskId, url: "/create/mock-assets/res-b0a-image.png", expiresAt: new Date(Date.now() + 600000).toISOString() }] }));
    }
    if (req.method === "POST" && pathname === "/resources/access") {
        let body = "";
        req.on("data", (chunk) => (body += chunk));
        req.on("end", () => {
            let payload = [];
            try {
                payload = JSON.parse(body || "[]");
            } catch {
                payload = [];
            }
            const items = (Array.isArray(payload) ? payload : []).map((item) => ({
                resourceId: item?.resourceId || "unknown",
                access: {
                    resourceId: item?.resourceId || "unknown",
                    requestedVariant: item?.variant || "original",
                    actualVariant: item?.variant || "original",
                    url: `/create/mock-assets/${encodeURIComponent(item?.resourceId || "unknown")}.png`,
                    delivery: "platform-local",
                    issuedAt: NOW(),
                    expiresAt: new Date(Date.now() + 600000).toISOString(),
                    refreshAt: new Date(Date.now() + 540000).toISOString(),
                    revision: "b0a-1",
                },
            }));
            for (const [key, expires] of accessUrls) if (expires <= Date.now()) accessUrls.delete(key);
            for (const item of items) {
                const issued = Date.now();
                item.access.url = `/create/b0a-access/${++accessRevision}.png`;
                item.access.issuedAt = new Date(issued).toISOString();
                item.access.expiresAt = new Date(issued + ACCESS_TTL_MS).toISOString();
                item.access.refreshAt = new Date(issued + ACCESS_REFRESH_MS).toISOString();
                accessUrls.set(item.access.url, issued + ACCESS_TTL_MS);
            }
            send(res, 200, envelope({ items }));
        });
        return;
    }
    if (req.method === "GET" && pathname === "/resources/storage-usage") {
        return send(res, 200, envelope({ usage: { usedBytes: 1048576, totalBytes: 1073741824, baseBytes: 1073741824, purchasedBytes: 0, overLimit: false, readOnly: false } }));
    }
    if (req.method === "POST" && /^\/resources(\/|$)/.test(pathname)) {
        return sendError(res, 403, "upload_disabled_b1a", "upload disabled in B1a");
    }
    log({ method: req.method, path: url.pathname, status: 404, api: true, note: "unmocked" });
    return sendError(res, 404, "mock_not_found", `unmocked api: ${pathname}`);
}

const server = createServer((req, res) => {
    const url = new URL(req.url, `http://127.0.0.1:${PORT}`);
    const started = Date.now();
    res.on("finish", () => {
        log({
            method: req.method,
            path: url.pathname,
            query: url.search || "",
            status: res.statusCode,
            accept: req.headers.accept || "",
            range: req.headers.range || "",
            contentType: req.headers["content-type"] || "",
            session: sessionState(req),
            durationMs: Date.now() - started,
        });
    });

    // Negative gate only for media assets; HTML/JS/CSS must keep normal Range behaviour.
    const mediaPath = url.pathname.startsWith("/create/mock-assets/") || url.pathname.startsWith("/create/b0a-access/");
    if (req.headers.range && mediaPath) return sendError(res, 403, "range_disabled_b0a", "Range disabled in B0-A");
    if (url.pathname === "/create/mock-assets/res-b0a-image.png") {
        res.writeHead(200, { "content-type": "image/png", "cache-control": "no-store" });
        return res.end(FIXTURE_IMAGE);
    }
    if (url.pathname.startsWith("/create/b0a-access/")) {
        if (sessionState(req) !== "active") return sendError(res, 401, "session_expired", "session required");
        const expires = accessUrls.get(url.pathname);
        if (!expires || Date.now() >= expires) return sendError(res, 410, "access_expired", "access URL expired");
        res.writeHead(200, { "content-type": "image/png", "cache-control": "no-store" });
        return res.end(FIXTURE_IMAGE);
    }
    if (url.pathname === "/create") {
        res.writeHead(302, { location: "/create/" });
        return res.end();
    }
    if (url.pathname === "/" || url.pathname === "/index.html") {
        res.writeHead(302, { location: "/create/" });
        return res.end();
    }
    if (url.pathname.startsWith("/api/")) return handleApi(req, res, url);
    if (url.pathname.startsWith("/create/")) return serveStatic(req, res, url.pathname);
    sendError(res, 404, "not_found", `not found: ${url.pathname}`);
});

server.listen(PORT, "127.0.0.1", async () => {
    if (!args["self-test"]) {
        console.log(`b0a mock bff listening on http://127.0.0.1:${PORT}/create/ dist=${DIST} log=${LOG}`);
        return;
    }
    const base = `http://127.0.0.1:${PORT}`;
    const active = { cookie: "b0a_session=active" };
    const results = [];
    const check = (name, ok, detail = "") => {
        results.push({ name, ok });
        console.log(`${ok ? "PASS" : "FAIL"} ${name}${detail ? ` (${detail})` : ""}`);
    };
    try {
        const features = await fetch(`${base}/api/features`, { headers: active }).then((r) => r.json());
        check("features gate upload/video off", features?.data?.features?.b0aUploadEnabled === false && features?.data?.features?.b0aVideoPreviewEnabled === false);

        const upload = await fetch(`${base}/api/resources`, { method: "POST", headers: active, body: new FormData() });
        check("upload rejected 403", upload.status === 403 && (await upload.json()).reason === "upload_disabled_b1a");

        const rangeMedia = await fetch(`${base}/create/mock-assets/res-b0a-image.png`, { headers: { ...active, range: "bytes=0-1" } });
        check("range rejected on media", rangeMedia.status === 403 && (await rangeMedia.json()).reason === "range_disabled_b0a");

        const rangePage = await fetch(`${base}/api/features`, { headers: { ...active, range: "bytes=0-1" } });
        check("range allowed off media", rangePage.status !== 403, `status=${rangePage.status}`);

        const issued = await fetch(`${base}/api/resources/access`, { method: "POST", headers: { ...active, "content-type": "application/json" }, body: JSON.stringify([{ resourceId: "res-b0a-image", purpose: "display", variant: "original" }]) }).then((r) => r.json());
        const access = issued?.data?.items?.[0]?.access;
        const ttl = Date.parse(access?.expiresAt) - Date.parse(access?.issuedAt);
        check("access ttl has margin", Number.isFinite(ttl) && ttl >= 3000, `${ttl}ms`);
        check("access fresh 200", (await fetch(base + access.url, { headers: active })).status === 200);
        await new Promise((resolve) => setTimeout(resolve, ttl + 150));
        check("access expired 410", (await fetch(base + access.url, { headers: active })).status === 410);
        check("access requires session", (await fetch(base + access.url, { headers: { cookie: "b0a_session=expired" } })).status === 401);

        const sse = await fetch(`${base}/api/tasks/b0a-reorder/text-events?after=1`, { headers: { ...active, accept: "text/event-stream" } }).then((r) => r.text());
        check("sse reorder duplicate + terminal", sse.includes("DUPLICATE") && sse.includes("terminal") && sse.includes("id: 3") && sse.includes("id: 2"));

        const stalled = await fetch(`${base}/api/tasks/b0a-error/text-events`, { headers: { ...active, accept: "text/event-stream" } });
        check("sse error fixture 503", stalled.status === 503);
    } catch (error) {
        results.push({ name: "self-test-exception", ok: false });
        console.log(`FAIL self-test-exception (${error})`);
    }
    const failed = results.filter((item) => !item.ok).length;
    console.log(`SELF_TEST ${failed ? "FAIL" : "PASS"} checks=${results.length} failed=${failed}`);
    server.close(() => process.exit(failed ? 1 : 0));
});
