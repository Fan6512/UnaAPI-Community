// P7-5 资源门禁检查器自测。
// 运行：node --test scripts/ci/check-resource-tests.test.mjs
//
// 关键目标：登记清单中的必需用例不能被静默遗漏（少一条日志必须整体失败），
// SKIP / fail / 改名 / 零匹配 / 空输出 / 坏 JSON / 非零退出码 / 未完成 必须失败。

import test from "node:test";
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtempSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

import { evaluate, loadRegistry, slugFor } from "./check-resource-tests.mjs";

const HERE = path.dirname(fileURLToPath(import.meta.url));
const CHECKER = path.join(HERE, "check-resource-tests.mjs");
const ENTRIES = loadRegistry();

const EXPECTED = {
  mysql: [
    "internal/wallet/mysqlrepo::TestAdminWalletAdjustmentMySQLAtomicity",
    "internal/referral/mysqlrepo::TestDailySettlementAtomicMySQL8",
    "internal/payment/mysqlrepo::TestReconcileMySQLCodeAndRechargeAfterRestart",
    "internal/payment/mysqlrepo::TestCommittedCodeRecoveryMySQL",
    "internal/outbox/mysqlrepo::TestClaimTokenFencesSameWorkerAfterReclaimMySQL8",
    "internal/taskadmin/mysqlrepo::TestTaskAdminHidesClaimTokenMySQL8",
  ],
  redis: [
    "internal/ratelimit::TestFixedWindowRealRedis",
    "internal/auth/redisrepo::TestRedisIntegrationRotationAndReuseDetection",
  ],
};

function entryFor(name) {
  const found = ENTRIES.find((entry) => `${entry.package}::${entry.test}` === name);
  assert.ok(found, `registry must contain ${name}`);
  return found;
}

// 生成与 `go test -json` 结构一致的输出。
function goTestLog(entry, { testAction = "pass", packageAction = "pass", testName, pkg } = {}) {
  const base = { Time: "2026-11-12T00:00:00.000Z", Package: pkg ?? entry.package };
  const name = testName ?? entry.test;
  const lines = [{ ...base, Action: "start" }];
  lines.push({ ...base, Action: "run", Test: name });
  lines.push({ ...base, Action: "output", Test: name, Output: `=== RUN   ${name}\n` });
  if (testAction === "pass") {
    lines.push({ ...base, Action: "output", Test: name, Output: "--- PASS\n" });
    lines.push({ ...base, Action: "pass", Test: name, Elapsed: 0.12 });
  }
  if (testAction === "skip") {
    lines.push({ ...base, Action: "output", Test: name, Output: "--- SKIP: MYSQL_TEST_DSN is not set\n" });
    lines.push({ ...base, Action: "skip", Test: name, Elapsed: 0 });
  }
  if (testAction === "fail") {
    lines.push({ ...base, Action: "output", Test: name, Output: "--- FAIL\n" });
    lines.push({ ...base, Action: "fail", Test: name, Elapsed: 0.2 });
  }
  if (packageAction === "pass") {
    lines.push({ ...base, Action: "pass", Elapsed: 0.4 });
  }
  if (packageAction === "fail") {
    lines.push({ ...base, Action: "fail", Elapsed: 0.4 });
  }
  return lines.map((line) => JSON.stringify(line)).join("\n") + "\n";
}

const MODULE = "github.com/Fan6512/UnaAPI-Community/services/business-api";

function writeRun(dir, entry, { exitCode = 0, log = goTestLog(entry, { pkg: `${MODULE}/${entry.package}` }) } = {}) {
  writeFileSync(path.join(dir, `${slugFor(entry)}.exit`), `${exitCode}\n`);
  if (log !== null) writeFileSync(path.join(dir, `${slugFor(entry)}.jsonl`), log);
}

function newDir() {
  return mkdtempSync(path.join(tmpdir(), "p75-resource-gate-"));
}

function runChecker(args) {
  return spawnSync(process.execPath, [CHECKER, ...args], { encoding: "utf8" });
}

test("注册清单精确覆盖 8 个必需用例（6 MySQL + 2 Redis）", () => {
  assert.equal(ENTRIES.length, 8);
  for (const [resource, names] of Object.entries(EXPECTED)) {
    const actual = ENTRIES.filter((entry) => entry.resource === resource)
      .map((entry) => `${entry.package}::${entry.test}`)
      .sort();
    assert.deepEqual(actual, [...names].sort(), `${resource} 必需用例与登记清单不一致`);
  }
  const slugs = ENTRIES.map((entry) => slugFor(entry));
  assert.equal(new Set(slugs).size, slugs.length, "slug 必须唯一，否则证据会互相覆盖");
});

test("MySQL 库名唯一，支付用例使用 unaapi_p0_ 前缀", () => {
  const databases = ENTRIES.filter((entry) => entry.resource === "mysql").map((entry) => entry.database);
  assert.equal(new Set(databases).size, databases.length, "每个 MySQL 用例必须使用独立库");
  for (const entry of ENTRIES.filter((item) => item.resource === "mysql")) {
    assert.notEqual(entry.database.trim(), "", `${entry.test} 缺少 database`);
    if (entry.package.startsWith("internal/payment/")) {
      assert.ok(entry.database.startsWith("unaapi_p0_"), `${entry.test} 库名必须满足源码 unaapi_p0_ 前缀要求`);
    }
  }
});

test("限流用例登记 integration build tag，其余用例不额外加 tag", () => {
  for (const entry of ENTRIES) {
    const expected = entry.test === "TestFixedWindowRealRedis" ? "integration" : "";
    assert.equal(entry.buildTags, expected, `${entry.test} buildTags 登记错误`);
  }
});

test("PASS：go test -json 的完整模块路径能匹配模块相对登记包", () => {
  const entry = entryFor("internal/ratelimit::TestFixedWindowRealRedis");
  const log = goTestLog(entry, {
    pkg: "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/ratelimit",
  });
  const result = evaluate(entry, log, 0);
  assert.equal(result.ok, true, result.errors.join("; "));
});

test("PASS：6 个 MySQL 证据齐全时检查器退出 0", () => {
  const dir = newDir();
  for (const entry of ENTRIES.filter((item) => item.resource === "mysql")) writeRun(dir, entry);
  const result = runChecker(["--resource", "mysql", "--dir", dir]);
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stdout, /6\/6/);
});

test("PASS：2 个 Redis 证据齐全时检查器退出 0", () => {
  const dir = newDir();
  for (const entry of ENTRIES.filter((item) => item.resource === "redis")) writeRun(dir, entry);
  const result = runChecker(["--resource", "redis", "--dir", dir]);
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stdout, /2\/2/);
});

test("FAIL：同名测试出现在其他包的路径后缀下时失败", () => {
  const entry = entryFor("internal/auth/redisrepo::TestRedisIntegrationRotationAndReuseDetection");
  const log = goTestLog(entry, { pkg: `${MODULE}/internal/auth/redisrepo-copy` });
  const result = evaluate(entry, log, 0);
  assert.equal(result.ok, false);
  assert.ok(result.errors.some((message) => message.includes("登记包为")));
});

test("FAIL：必需用例被静默遗漏（少一份日志）时整体失败", () => {
  const dir = newDir();
  const entries = ENTRIES.filter((item) => item.resource === "mysql");
  for (const entry of entries.slice(1)) writeRun(dir, entry);
  const missing = entries[0];
  const result = runChecker(["--resource", "mysql", "--dir", dir]);
  assert.equal(result.status, 1, "缺少必需用例日志必须失败");
  assert.match(result.stderr, new RegExp(missing.test));
  assert.match(result.stderr, /1\/6/);
});

test("FAIL：必需用例 SKIP（连接变量缺失被吞掉）时失败", () => {
  const entry = entryFor("internal/wallet/mysqlrepo::TestAdminWalletAdjustmentMySQLAtomicity");
  const result = evaluate(entry, goTestLog(entry, { testAction: "skip" }), 0);
  assert.equal(result.ok, false);
  assert.ok(result.errors.some((message) => message.includes("SKIP")));
});

test("FAIL：必需用例 fail 时失败", () => {
  const entry = entryFor("internal/referral/mysqlrepo::TestDailySettlementAtomicMySQL8");
  const result = evaluate(entry, goTestLog(entry, { testAction: "fail", packageAction: "fail" }), 1);
  assert.equal(result.ok, false);
  assert.ok(result.errors.some((message) => message.includes("fail")));
  assert.ok(result.errors.some((message) => message.includes("退出码")));
});

test("FAIL：测试改名造成零匹配时失败", () => {
  const entry = entryFor("internal/payment/mysqlrepo::TestCommittedCodeRecoveryMySQL");
  const result = evaluate(entry, goTestLog(entry, { testName: "TestCommittedCodeRecoveryMySQLRenamed" }), 0);
  assert.equal(result.ok, false);
  assert.ok(result.errors.some((message) => message.includes("零匹配")));
});

test("FAIL：输出为空时失败", () => {
  const entry = entryFor("internal/ratelimit::TestFixedWindowRealRedis");
  const result = evaluate(entry, "", 0);
  assert.equal(result.ok, false);
  assert.ok(result.errors.some((message) => message.includes("输出为空")));
});

test("FAIL：JSON 损坏时失败", () => {
  const entry = entryFor("internal/ratelimit::TestFixedWindowRealRedis");
  const log = `{"Action":"run","Package":"${entry.package}","Test":"${entry.test}"}\nnot-json\n`;
  const result = evaluate(entry, log, 0);
  assert.equal(result.ok, false);
  assert.ok(result.errors.some((message) => message.includes("不是合法 JSON")));
});

test("FAIL：退出码非 0 时失败", () => {
  const entry = entryFor("internal/auth/redisrepo::TestRedisIntegrationRotationAndReuseDetection");
  const result = evaluate(entry, goTestLog(entry), 1);
  assert.equal(result.ok, false);
  assert.ok(result.errors.some((message) => message.includes("退出码")));
});

test("FAIL：测试启动但没有终态（超时/中断）时失败", () => {
  const entry = entryFor("internal/auth/redisrepo::TestRedisIntegrationRotationAndReuseDetection");
  const log = `${JSON.stringify({ Action: "run", Package: entry.package, Test: entry.test })}\n`;
  const result = evaluate(entry, log, 0);
  assert.equal(result.ok, false);
  assert.ok(result.errors.some((message) => message.includes("未完成")));
});

test("FAIL：包级结果为 fail 时失败", () => {
  const entry = entryFor("internal/wallet/mysqlrepo::TestAdminWalletAdjustmentMySQLAtomicity");
  const result = evaluate(entry, goTestLog(entry, { packageAction: "fail" }), 0);
  assert.equal(result.ok, false);
  assert.ok(result.errors.some((message) => message.includes("包 internal/wallet/mysqlrepo")));
});

test("FAIL：退出码文件缺失时失败", () => {
  const dir = newDir();
  const entries = ENTRIES.filter((item) => item.resource === "redis");
  for (const entry of entries) writeRun(dir, entry);
  writeFileSync(path.join(dir, `${slugFor(entries[0])}.exit`), "not-a-number\n");
  const result = runChecker(["--resource", "redis", "--dir", dir]);
  assert.equal(result.status, 1);
  assert.match(result.stderr, /不是整数/);
});

test("--plan 输出可直接驱动执行，且字段与登记一致", () => {
  const result = runChecker(["--plan", "mysql"]);
  assert.equal(result.status, 0, result.stderr);
  const rows = result.stdout.trim().split("\n").map((line) => line.split("|"));
  assert.equal(rows.length, 6);
  for (const [pkg, name, tags, slug, database] of rows) {
    const entry = entryFor(`${pkg}::${name}`);
    assert.equal(tags, entry.buildTags);
    assert.equal(slug, slugFor(entry));
    assert.equal(database, entry.database);
  }
  const unknown = runChecker(["--plan", "postgres"]);
  assert.equal(unknown.status, 1);
});
