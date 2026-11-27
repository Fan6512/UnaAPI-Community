import { spawnSync } from "node:child_process";
import { fileURLToPath } from "node:url";
import path from "node:path";

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..", "..");
const promtool = process.env.PROMTOOL_BIN || "promtool";
const amtool = process.env.AMTOOL_BIN || "amtool";
const alertmanagerConfig = process.env.ALERTMANAGER_CONFIG_FILE || "deploy/monitoring/alertmanager/alertmanager.yml";

const checks = [
  [promtool, ["check", "config", "deploy/monitoring/prometheus/prometheus.yml"]],
  [promtool, ["check", "rules", "deploy/monitoring/prometheus/alerts/unaapi.rules.yml"]],
  [promtool, ["test", "rules", "deploy/monitoring/prometheus/tests/unaapi.rules.test.yml"]],
  [amtool, ["check-config", alertmanagerConfig]],
];

let failed = false;
for (const [command, args] of checks) {
  const result = spawnSync(command, args, { cwd: root, encoding: "utf8" });
  const label = `${path.basename(command)} ${args.join(" ")}`;
  if (result.stdout) process.stdout.write(result.stdout);
  if (result.stderr) process.stderr.write(result.stderr);
  if (result.error || result.status !== 0) {
    failed = true;
    console.error(`[FAIL] ${label}: ${result.error?.message || `exit ${result.status}`}`);
  } else {
    console.log(`[PASS] ${label}`);
  }
}

process.exitCode = failed ? 1 : 0;
