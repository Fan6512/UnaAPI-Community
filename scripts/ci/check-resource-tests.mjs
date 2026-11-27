#!/usr/bin/env node
// P7-5 资源测试门禁检查器。
//
// 唯一事实来源是同目录的 resource-tests.json：登记包路径、测试名、资源类型、
// 数据库名与必需 build tag。检查器只解析 `go test -json` 的真实输出，不做源码
// 发现，不用正则扫描冒充覆盖检查。
//
// 用法：
//   node scripts/ci/check-resource-tests.mjs --plan mysql
//     输出 "package|test|buildTags|slug|database" 行，供 CI 脚本逐条执行。
//   node scripts/ci/check-resource-tests.mjs --resource mysql --dir "$LOG_DIR"
//     校验目录内 <slug>.jsonl（go test -json 输出）与 <slug>.exit（进程退出码）。

import { existsSync, readFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const HERE = path.dirname(fileURLToPath(import.meta.url));
export const DEFAULT_REGISTRY = path.join(HERE, "resource-tests.json");

const TERMINAL_ACTIONS = new Set(["pass", "fail", "skip"]);

export function loadRegistry(file = DEFAULT_REGISTRY) {
  const parsed = JSON.parse(readFileSync(file, "utf8"));
  const entries = [];
  for (const [resource, items] of Object.entries(parsed)) {
    if (!Array.isArray(items)) throw new Error(`registry.${resource} must be an array`);
    for (const item of items) {
      for (const field of ["package", "test"]) {
        if (typeof item[field] !== "string" || item[field].trim() === "") {
          throw new Error(`registry.${resource} entry is missing "${field}"`);
        }
      }
      if (typeof item.buildTags !== "string") {
        throw new Error(`registry.${resource}/${item.test}: buildTags must be a string`);
      }
      if (typeof item.database !== "string") {
        throw new Error(`registry.${resource}/${item.test}: database must be a string`);
      }
      entries.push({
        resource,
        package: item.package,
        test: item.test,
        buildTags: item.buildTags,
        database: item.database,
      });
    }
  }
  return entries;
}

export function slugFor(entry) {
  return `${entry.package.split("/").join("-")}__${entry.test}`;
}

// `go test -json` 输出完整模块路径（github.com/.../internal/ratelimit），登记清单
// 使用模块相对路径（internal/ratelimit）。两者都必须精确匹配到同一包。
function packageMatches(eventPackage, entryPackage) {
  return eventPackage === entryPackage || eventPackage.endsWith(`/${entryPackage}`);
}

function parseEvents(text, errors) {
  const events = [];
  const lines = text.split("\n");
  for (let index = 0; index < lines.length; index += 1) {
    const line = lines[index].trim();
    if (line === "") continue;
    try {
      events.push(JSON.parse(line));
    } catch (error) {
      errors.push(`第 ${index + 1} 行不是合法 JSON：${error.message}`);
    }
  }
  return events;
}

// 校验单个必需用例：真实启动、真实 PASS、无 SKIP/FAIL、包结果 PASS、退出码 0。
export function evaluate(entry, logText, exitCode) {
  const errors = [];
  if (!Number.isInteger(exitCode)) {
    errors.push("缺少 go test 进程退出码");
  } else if (exitCode !== 0) {
    errors.push(`go test 退出码为 ${exitCode}，期望 0`);
  }
  const text = typeof logText === "string" ? logText : "";
  if (text.trim() === "") {
    errors.push("go test -json 输出为空：测试未执行或未产出证据");
    return { ok: false, errors };
  }

  const parseErrors = [];
  const events = parseEvents(text, parseErrors);
  if (parseErrors.length > 0) {
    errors.push(...parseErrors);
    return { ok: false, errors };
  }

  const own = events.filter((event) => event.Test === entry.test);
  if (own.length === 0) {
    errors.push(`零匹配：输出中没有 ${entry.package} 的必需测试 ${entry.test}（改名、未编译或 -run 未命中）`);
    return { ok: false, errors };
  }

  const foreign = own.find((event) => !packageMatches(event.Package, entry.package));
  if (foreign) {
    errors.push(`必需测试 ${entry.test} 出现在包 ${foreign.Package}，登记包为 ${entry.package}`);
  }
  if (!own.some((event) => event.Action === "run")) {
    errors.push(`必需测试 ${entry.test} 未启动（没有 run 事件）`);
  }
  const skipped = own.filter((event) => event.Action === "skip");
  if (skipped.length > 0) {
    errors.push(`必需测试 ${entry.test} 被 SKIP，资源门禁不允许跳过`);
  }
  const failed = own.filter((event) => event.Action === "fail");
  if (failed.length > 0) {
    errors.push(`必需测试 ${entry.test} 结果为 fail`);
  }
  const terminals = own.filter((event) => TERMINAL_ACTIONS.has(event.Action));
  if (terminals.length === 0) {
    errors.push(`必需测试 ${entry.test} 未完成（没有 pass/skip/fail 终态，可能超时或进程中断）`);
  } else if (skipped.length === 0 && failed.length === 0) {
    const last = terminals[terminals.length - 1];
    if (last.Action !== "pass") {
      errors.push(`必需测试 ${entry.test} 终态为 ${last.Action}，期望 pass`);
    }
  }

  const packageTerminal = events
    .filter((event) => packageMatches(event.Package, entry.package) && event.Test === undefined)
    .filter((event) => TERMINAL_ACTIONS.has(event.Action))
    .at(-1);
  if (!packageTerminal) {
    errors.push(`缺少包 ${entry.package} 的测试结果记录`);
  } else if (packageTerminal.Action !== "pass") {
    errors.push(`包 ${entry.package} 结果为 ${packageTerminal.Action}，期望 pass`);
  }

  return { ok: errors.length === 0, errors };
}

function readExitCode(file, errors) {
  if (!existsSync(file)) {
    errors.push(`缺少退出码文件 ${path.basename(file)}`);
    return Number.NaN;
  }
  const raw = readFileSync(file, "utf8").trim();
  if (!/^-?\d+$/.test(raw)) {
    errors.push(`退出码文件 ${path.basename(file)} 内容不是整数：${JSON.stringify(raw)}`);
    return Number.NaN;
  }
  return Number(raw);
}

function checkResource(entries, dir) {
  let failed = 0;
  for (const entry of entries) {
    const slug = slugFor(entry);
    const logPath = path.join(dir, `${slug}.jsonl`);
    const errors = [];
    let logText = "";
    if (!existsSync(logPath)) {
      errors.push(`缺少 go test -json 日志 ${path.basename(logPath)}`);
    } else {
      logText = readFileSync(logPath, "utf8");
    }
    const exitCode = readExitCode(path.join(dir, `${slug}.exit`), errors);
    const result = evaluate(entry, logText, exitCode);
    const all = [...errors, ...result.errors];
    if (all.length > 0) {
      failed += 1;
      console.error(`[FAIL] ${entry.package}::${entry.test}`);
      for (const message of all) {
        console.error(`  - ${message}`);
        console.log(`::error title=resource-test-gate::${entry.package}::${entry.test}: ${message}`);
      }
    } else {
      console.log(`[PASS] ${entry.package}::${entry.test} (exit ${exitCode}, ${entry.resource})`);
    }
  }
  if (failed > 0) {
    console.error(`[FAIL] ${failed}/${entries.length} 个必需 ${entries[0].resource} 测试未通过资源门禁`);
  } else {
    console.log(`[PASS] ${entries.length}/${entries.length} 个必需 ${entries[0].resource} 测试已真实执行并通过`);
  }
  return failed === 0 ? 0 : 1;
}

function parseArgs(argv) {
  const args = { plan: "", resource: "", dir: "", registry: "" };
  for (let index = 0; index < argv.length; index += 1) {
    const flag = argv[index];
    const value = argv[index + 1] ?? "";
    if (flag === "--plan") {
      args.plan = value;
      index += 1;
    } else if (flag === "--resource") {
      args.resource = value;
      index += 1;
    } else if (flag === "--dir") {
      args.dir = value;
      index += 1;
    } else if (flag === "--registry") {
      args.registry = value;
      index += 1;
    } else if (flag === "--help" || flag === "-h") {
      args.plan = "help";
    } else {
      throw new Error(`unknown argument: ${flag}`);
    }
  }
  return args;
}

function main() {
  const args = parseArgs(process.argv.slice(2));
  const registryPath = args.registry || DEFAULT_REGISTRY;

  if (args.plan === "help") {
    console.log("usage: check-resource-tests.mjs --plan <resource> | --resource <resource> --dir <logDir>");
    return 0;
  }
  const entries = loadRegistry(registryPath);

  if (args.plan) {
    const selected = entries.filter((entry) => entry.resource === args.plan);
    if (selected.length === 0) {
      console.error(`[FAIL] 注册清单中没有 ${args.plan} 资源测试`);
      return 1;
    }
    for (const entry of selected) {
      console.log([entry.package, entry.test, entry.buildTags, slugFor(entry), entry.database].join("|"));
    }
    return 0;
  }

  if (!args.resource || !args.dir) {
    console.error("usage: check-resource-tests.mjs --plan <resource> | --resource <resource> --dir <logDir>");
    return 1;
  }
  const selected = entries.filter((entry) => entry.resource === args.resource);
  if (selected.length === 0) {
    console.error(`[FAIL] 注册清单中没有 ${args.resource} 资源测试`);
    return 1;
  }
  return checkResource(selected, args.dir);
}

const isDirectRun =
  process.argv[1] !== undefined && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url);
if (isDirectRun) {
  try {
    process.exitCode = main();
  } catch (error) {
    console.error(`::error title=resource-test-gate::${error.message}`);
    console.error(`[FAIL] ${error.stack ?? error.message}`);
    process.exitCode = 1;
  }
}
