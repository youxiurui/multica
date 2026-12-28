import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { parse } from "yaml";
import { validateWindowsRelease } from "./verify-windows-release.mjs";
import { adaptChatContext } from "./prepare-windows-desktop.mjs";

function sample() {
  const file = { url: "multica-desktop-1.0.42-windows-x64.exe", size: 42, sha512: "digest" };
  return {
    version: "1.0.42",
    feed: parse(readFileSync(new URL("../apps/desktop/electron-builder.yml", import.meta.url), "utf8")).publish,
    cli: { version: "1.0.42", os: "windows", arch: "amd64", commit: "abc1234" },
    commit: "abc1234".padEnd(40, "0"),
    manifest: { version: "1.0.42", files: [file], path: file.url, sha512: "digest" },
    sha512: "digest",
    size: 42,
  };
}

test("the configured desktop feed accepts a matching Windows release", () => {
  validateWindowsRelease(sample());
});

for (const [label, change] of [
  ["upstream owner", (r) => { r.feed.owner = "multica-ai"; }],
  ["wrong repository", (r) => { r.feed.repo = "other"; }],
  ["wrong channel", (r) => { r.feed.channel = "latest-arm64"; }],
  ["stale CLI", (r) => { r.cli.version = "0.17.4"; }],
  ["different source", (r) => { r.cli.commit = "deadbee"; }],
  ["stale metadata", (r) => { r.manifest.version = "0.17.4"; }],
  ["redirected installer", (r) => { r.manifest.files[0].url = "https://example.org/test.exe"; }],
  ["bad size", (r) => { r.size++; }],
  ["bad checksum", (r) => { r.sha512 = "wrong"; }],
]) {
  test("rejects " + label, () => {
    const data = sample();
    change(data);
    assert.throws(() => validateWindowsRelease(data));
  });
}

test("the pinned desktop bridge preserves fork additions and removals", () => {
  const diff = [
    ' import { useLocale, useT } from "../../i18n";',
    '+import { ChatDeleteDialog } from "./chat-delete-dialog";',
    '           <div className="mt-0.5 flex items-center gap-2">',
    '-            {isConfirmingDelete ? (',
  ].join("\n");
  const patch = adaptChatContext(diff);
  assert.match(patch, /resolveChatFailureMeta/);
  assert.match(patch, /min-h-4/);
  assert.deepEqual(patch.match(/^[+-].*$/gm), diff.match(/^[+-].*$/gm));
});
