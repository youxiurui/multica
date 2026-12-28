// Temporary bridge for the fork's 0.17.1 base. Build the desktop against the
// pinned 0.17.4 tree without changing the server, CLI or the user's branch.
import { execFileSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { pathToFileURL } from "node:url";

const base = "cf03a74d98a1e092832061343c96661649c20270";
const desktop = "62f74502cde24882c5cced6ee8d96310112c1274";

function git(...args) {
  return execFileSync("git", args, { encoding: "utf8", maxBuffer: 64 * 1024 * 1024 });
}

// Only context lines differ for these three hunks. Keep all added imports
// and the minimum row height introduced by upstream.
export function adaptChatContext(diff) {
  return diff
    .replace(' import { useRightSidebarShortcut } from "../../layout/animated-right-sidebar";\n+import { ChatDeleteDialog }',
             ' import { ChatAutomationButton } from "./chat-automation-button";\n+import { ChatDeleteDialog }')
    .replace(' import { useLocale, useT } from "../../i18n";\n+import { ChatDeleteDialog }',
             ' import { resolveChatFailureMeta } from "../lib/chat-failure";\n+import { ChatDeleteDialog }')
    .replace('           <div className="mt-0.5 flex items-center gap-2">\n-            {isConfirmingDelete',
             '           <div className="mt-0.5 flex min-h-4 items-center gap-2">\n-            {isConfirmingDelete');
}

function prepare() {
  if (process.env.GITHUB_ACTIONS !== "true" || process.env.GITHUB_REPOSITORY !== "youxiurui/multica" ||
      git("rev-parse", "HEAD").trim() !== process.env.GITHUB_SHA || git("status", "--porcelain").trim()) {
    throw new Error("Requires a clean, disposable Actions checkout of the fork");
  }
  const version = JSON.parse(readFileSync("apps/desktop/package.json", "utf8")).version;
  if (version !== "0.17.1") {
    if (!/^\d+\.\d+\.\d+$/.test(version) || version.localeCompare("0.17.4", "en", { numeric: true }) < 0)
      throw new Error("Unexpected desktop base " + version);
    return;
  }
  const surface = ["apps/desktop", "packages", "package.json", "pnpm-workspace.yaml", "pnpm-lock.yaml", ".npmrc"];
  const diff = git("diff", "--binary", "--no-renames", "-U1", base, "HEAD", "--", ...surface);
  git("fetch", "--no-tags", "--depth=1", "https://github.com/multica-ai/multica.git", desktop);
  // Include all workspace manifests matching the upstream lockfile, but keep
  // the fork's Windows packaging checks, workflow and customized Go sources.
  git("restore", "--source=" + desktop, "--staged", "--worktree", "--", ".", ":(exclude)server", ":(exclude)scripts", ":(exclude).github");
  execFileSync("git", ["apply", "--cached", "--whitespace=nowarn", "-"], { input: adaptChatContext(diff) });
  git("restore", "--worktree", "--", ...surface);
  if (JSON.parse(readFileSync("apps/desktop/package.json", "utf8")).version !== "0.17.4")
    throw new Error("Incorrect desktop base");
}

if (import.meta.url === pathToFileURL(process.argv[1]).href) prepare();
