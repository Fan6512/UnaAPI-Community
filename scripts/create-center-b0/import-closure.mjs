#!/usr/bin/env node
// Static import closure for the B0-A slice entries.
// This is one half of A2 evidence; the Vite build manifest and the HAR are the other halves.
//
// Usage: node scripts/create-center-b0/import-closure.mjs --root <web> --out <json> <entry...>

import { readFileSync, writeFileSync } from "node:fs";
import { dirname, extname, resolve, relative, sep } from "node:path";

const argv = process.argv.slice(2);
const rootIndex = argv.indexOf("--root");
const outIndex = argv.indexOf("--out");
const ROOT = resolve(argv[rootIndex + 1]);
const OUT = resolve(argv[outIndex + 1]);
const ENTRIES = argv.filter((_, index) => index !== rootIndex && index !== rootIndex + 1 && index !== outIndex && index !== outIndex + 1);

const EXTS = [".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".json", ".css", ".scss", ".svg"];
const FORBIDDEN = [
    { name: "create-home", test: /(^|\/)pages\/create\/(index|creation-agent-entry|creation-conversations|creation-inspiration|creation-recent-canvases|creation-workspace|creation-runtime|creation-submit-gate)(\/|\.|$)/ },
    { name: "canvas", test: /(^|\/)pages\/canvas(\/|$)/ },
    { name: "agent", test: /(^|\/)(canvas-cloud-agent|use-agent-panel-dock)(\/|\.|$)/ },
    { name: "plugin", test: /(^|\/)pages\/plugins(\/|$)/ },
    { name: "projects", test: /(^|\/)pages\/projects(\/|$)/ },
    { name: "admin", test: /(^|\/)pages\/admin(\/|$)/ },
    { name: "ecommerce", test: /(^|\/)pages\/ecommerce(\/|$)/ },
    { name: "tldraw", test: /tldraw/i },
    { name: "excalidraw", test: /excalidraw/i },
];

function rel(file) {
    return relative(ROOT, file).split(sep).join("/");
}

function resolveSpecifier(fromFile, spec) {
    if (spec.startsWith("@/")) return resolveFile(resolve(ROOT, "src", spec.slice(2)));
    if (spec.startsWith(".")) return resolveFile(resolve(dirname(fromFile), spec));
    return null;
}

function resolveFile(base) {
    if (extname(base) && EXTS.includes(extname(base))) {
        try {
            readFileSync(base);
            return base;
        } catch {
            return null;
        }
    }
    for (const ext of EXTS) {
        const candidate = `${base}${ext}`;
        try {
            readFileSync(candidate);
            return candidate;
        } catch {
            // next
        }
    }
    for (const ext of EXTS) {
        const candidate = resolve(base, `index${ext}`);
        try {
            readFileSync(candidate);
            return candidate;
        } catch {
            // next
        }
    }
    return null;
}

const SPEC_PATTERNS = [
    /\bimport\s+(?:type\s+)?(?:[^"'`]*?\s+from\s+)?["']([^"']+)["']/g,
    /\bexport\s+(?:type\s+)?(?:\*|\{[^}]*\})\s+from\s+["']([^"']+)["']/g,
    /\bimport\s*\(\s*["']([^"']+)["']\s*\)/g,
    /\brequire\s*\(\s*["']([^"']+)["']\s*\)/g,
];

function collect(file) {
    // Type-only imports/exports are erased by the compiler and never reach the runtime graph.
    const source = readFileSync(file, "utf8")
        .replace(/^\s*import\s+type\s+[^;]*;?\s*$/gm, "")
        .replace(/^\s*export\s+type\s+[^;]*;?\s*$/gm, "");
    const staticSpecs = new Set();
    const dynamicSpecs = new Set();
    for (const pattern of SPEC_PATTERNS) {
        const isDynamic = pattern.source.includes("import\\s*\\(");
        for (const match of source.matchAll(pattern)) {
            (isDynamic ? dynamicSpecs : staticSpecs).add(match[1]);
        }
    }
    return { staticSpecs: [...staticSpecs], dynamicSpecs: [...dynamicSpecs] };
}

function walk(entry) {
    const staticClosure = new Set();
    const dynamicEdges = [];
    const external = new Map();
    const unresolved = [];
    const queue = [entry];
    const seen = new Set();
    while (queue.length) {
        const current = queue.shift();
        if (seen.has(current)) continue;
        seen.add(current);
        staticClosure.add(rel(current));
        if (![".ts", ".tsx", ".js", ".jsx", ".mjs"].includes(extname(current))) continue;
        const { staticSpecs, dynamicSpecs } = collect(current);
        for (const spec of staticSpecs) {
            const resolved = resolveSpecifier(current, spec);
            if (!resolved) {
                const pkg = spec.startsWith("@") ? spec.split("/").slice(0, 2).join("/") : spec.split("/")[0];
                external.set(pkg, (external.get(pkg) || 0) + 1);
                if (spec.startsWith("@/") || spec.startsWith(".")) unresolved.push({ from: rel(current), spec });
                continue;
            }
            queue.push(resolved);
        }
        for (const spec of dynamicSpecs) {
            const resolved = resolveSpecifier(current, spec);
            if (resolved) dynamicEdges.push({ from: rel(current), to: rel(resolved), spec });
            else {
                const pkg = spec.startsWith("@") ? spec.split("/").slice(0, 2).join("/") : spec.split("/")[0];
                external.set(pkg, (external.get(pkg) || 0) + 1);
                dynamicEdges.push({ from: rel(current), to: `pkg:${pkg}`, spec, external: true });
            }
        }
    }
    const forbiddenHits = FORBIDDEN.flatMap((rule) => [...staticClosure].filter((path) => rule.test.test(path)).map((path) => ({ rule: rule.name, path })));
    return {
        entry: rel(entry),
        static_count: staticClosure.size,
        static_closure: [...staticClosure].sort(),
        dynamic_edges: dynamicEdges,
        external_packages: Object.fromEntries([...external.entries()].sort((a, b) => a[0].localeCompare(b[0]))),
        unresolved,
        forbidden_static_hits: forbiddenHits,
    };
}

const result = {
    generated_at: new Date().toISOString(),
    root: ROOT,
    entries: ENTRIES.map((entry) => walk(resolve(ROOT, entry))),
};
writeFileSync(OUT, `${JSON.stringify(result, null, 2)}\n`, "utf8");
for (const entry of result.entries) {
    console.log(`${entry.entry}: static=${entry.static_count} dynamic=${entry.dynamic_edges.length} external=${Object.keys(entry.external_packages).length} forbidden=${entry.forbidden_static_hits.length}`);
}
