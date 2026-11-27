import { readFileSync, existsSync } from "node:fs";
import { fileURLToPath } from "node:url";
import assert from "node:assert/strict";
import test from "node:test";

const html = readFileSync(new URL("../out/models/index.html", import.meta.url), "utf8");
test("exports an honest accessible catalog even without Business API", () => {
  assert.match(html, /<h1>模型广场<\/h1>/);
  assert.match(html, /模型目录快照/);
  assert.match(html, /不代表实时可用性/);
  assert.match(html, /本次目录快照未能获取/);
  assert.doesNotMatch(html, /暂无已发布模型|100%/);
});
test("model links resolve to exported pages or the existing Console model route", () => {
  const links = [...html.matchAll(/href="([^"]+)"/g)].map(match => match[1]);
  const modelLinks = links.filter(link => /^\/models(?:\/|$)/.test(link));
  assert.ok(modelLinks.length > 0);
  for (const link of modelLinks) {
    assert.ok(/^\/models\/?$/.test(link), `unexpected model detail link: ${link}`);
    assert.ok(existsSync(fileURLToPath(new URL("../out/models/index.html", import.meta.url))));
  }
  assert.ok(links.includes("/console/models/"));
  assert.ok(existsSync(new URL("../../console/app/console/models/page.tsx", import.meta.url)));
});
