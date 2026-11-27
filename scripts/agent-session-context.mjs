import { readdir, readFile } from "node:fs/promises";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const repositoryRoot = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const sanshuPromptPath = join(repositoryRoot, "sanshu_prompt_word.md");
const projectContextPath = join(repositoryRoot, "PROJECT_CONTEXT.md");
const workRoot = join(repositoryRoot, "docs", "aegis", "work");

async function findResumeStates(directory) {
  const entries = await readdir(directory, { withFileTypes: true });
  const states = [];

  for (const entry of entries) {
    const entryPath = join(directory, entry.name);

    if (entry.isDirectory()) {
      states.push(...(await findResumeStates(entryPath)));
    } else if (entry.name === "resume-state-hint.json") {
      states.push(JSON.parse(await readFile(entryPath, "utf8")));
    }
  }

  return states;
}

async function loadLatestResumeState() {
  try {
    const states = await findResumeStates(workRoot);

    // 以显式更新时间选取恢复状态，避免目录名或文件时间把 Agent 导向旧 Batch。
    return states.sort(
      (left, right) => Date.parse(right.updatedAt ?? 0) - Date.parse(left.updatedAt ?? 0),
    )[0];
  } catch (error) {
    if (error?.code === "ENOENT") {
      return null;
    }

    throw error;
  }
}

const sanshuPrompt = await readFile(sanshuPromptPath, "utf8");
const projectContext = await readFile(projectContextPath, "utf8");
const resumeState = await loadLatestResumeState();
const sections = [
  sanshuPrompt.trim(),
  "# UnaAPI 自动加载项目上下文",
  projectContext.trim(),
];

if (resumeState) {
  sections.push("# 当前 Aegis 恢复状态", JSON.stringify(resumeState, null, 2));
}

sections.push(
  "# Batch 路由",
  "收到‘实现 Batch X’或‘/batch X’时，严格执行 AGENTS.md 的‘Batch 开工协议’，不得按文件修改时间猜测计划或越过三术门禁。",
);

process.stdout.write(`${sections.join("\n\n")}\n`);
