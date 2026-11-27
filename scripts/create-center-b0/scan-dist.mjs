#!/usr/bin/env node
// Final-dist scan for tldraw / third-party markers and license inventory.
// Usage: node scripts/create-center-b0/scan-dist.mjs --dist <dist> --web <web> --out <json>

import { readdirSync, readFileSync, statSync, writeFileSync, existsSync } from "node:fs";
import { extname, join, resolve, relative, sep } from "node:path";

const argv = process.argv.slice(2);
const get = (name) => resolve(argv[argv.indexOf(name) + 1]);
const DIST = get("--dist");
const WEB = get("--web");
const OUT = get("--out");

const CODE_EXT = new Set([".js", ".mjs", ".cjs", ".css", ".html", ".json"]);
const MARKERS = [
    "@tldraw",
    "tldraw-license",
    "licenseKey",
    "getLicenseKey",
    "TldrawEditor",
    "TLLicense",
    "TLDRAW",
    "excalidraw",
    "@excalidraw",
    "@ffmpeg/",
    "leafer",
    "three.module",
];

function walk(dir, list = []) {
    for (const name of readdirSync(dir)) {
        const full = join(dir, name);
        const stat = statSync(full);
        if (stat.isDirectory()) walk(full, list);
        else list.push({ path: relative(DIST, full).split(sep).join("/"), bytes: stat.size });
    }
    return list;
}

const files = walk(DIST);
const totalBytes = files.reduce((sum, file) => sum + file.bytes, 0);
const byExt = {};
for (const file of files) {
    const ext = extname(file.path).toLowerCase() || "(none)";
    byExt[ext] = byExt[ext] || { files: 0, bytes: 0 };
    byExt[ext].files += 1;
    byExt[ext].bytes += file.bytes;
}

const markerHits = Object.fromEntries(MARKERS.map((marker) => [marker, []]));
for (const file of files) {
    if (!CODE_EXT.has(extname(file.path).toLowerCase())) continue;
    const source = readFileSync(join(DIST, file.path), "utf8");
    for (const marker of MARKERS) {
        if (source.includes(marker)) markerHits[marker].push(file.path);
    }
}

const tldrawNamedFiles = files.filter((file) => /tldraw/i.test(file.path)).map((file) => file.path);

// License inventory: installed dependency tree (lockfile-installed) + declared deps.
const licenses = [];
const nodeModules = join(WEB, "node_modules");
if (existsSync(nodeModules)) {
    for (const name of readdirSync(nodeModules)) {
        const candidates = name.startsWith("@") ? readdirSync(join(nodeModules, name)).map((sub) => `${name}/${sub}`) : [name];
        for (const pkgName of candidates) {
            const pkgJson = join(nodeModules, pkgName, "package.json");
            if (!existsSync(pkgJson)) continue;
            try {
                const pkg = JSON.parse(readFileSync(pkgJson, "utf8"));
                licenses.push({ package: pkgName, version: pkg.version || "", license: typeof pkg.license === "string" ? pkg.license : pkg.license?.type || "UNKNOWN" });
            } catch {
                licenses.push({ package: pkgName, version: "", license: "UNREADABLE" });
            }
        }
    }
}
licenses.sort((a, b) => a.package.localeCompare(b.package));
const licenseCounts = licenses.reduce((acc, item) => {
    acc[item.license] = (acc[item.license] || 0) + 1;
    return acc;
}, {});

const result = {
    generated_at: new Date().toISOString(),
    dist: DIST,
    file_count: files.length,
    total_bytes: totalBytes,
    by_extension: byExt,
    tldraw_named_files: tldrawNamedFiles,
    marker_hits: markerHits,
    tldraw_code_present: tldrawNamedFiles.length > 0 || markerHits["@tldraw"].length > 0 || markerHits["licenseKey"].length > 0 || markerHits["TldrawEditor"].length > 0,
    license_summary: licenseCounts,
    license_count: licenses.length,
    licenses,
    largest_files: [...files].sort((a, b) => b.bytes - a.bytes).slice(0, 20),
};
writeFileSync(OUT, `${JSON.stringify(result, null, 2)}\n`, "utf8");
console.log(JSON.stringify({ dist: DIST, files: files.length, bytes: totalBytes, tldraw_code_present: result.tldraw_code_present, licenses: licenses.length, license_summary: licenseCounts }, null, 2));
