// Check the installed update feed and the exact bytes that will be published.
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { createReadStream, readFileSync, statSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { parse } from "yaml";

export function validateWindowsRelease({ version, feed, manifest, cli, commit, size, sha512 }) {
  assert.match(version, /^1\.0\.[1-9]\d*$/);
  assert.equal(feed.provider, "github");
  assert.equal(feed.owner, "youxiurui");
  assert.equal(feed.repo, "multica");
  assert.equal(feed.channel ?? "latest", "latest");
  assert.equal(cli.version, version);
  assert.equal(cli.os, "windows");
  assert.equal(cli.arch, "amd64");
  assert.match(cli.commit, /^[0-9a-f]{7,40}$/);
  assert.ok(commit.startsWith(cli.commit), "The bundled CLI was built from another commit");
  const name = `multica-desktop-${version}-windows-x64.exe`;
  assert.equal(manifest.version, version);
  assert.equal(manifest.files.length, 1);
  const [file] = manifest.files;
  assert.equal(file.url, name);
  assert.equal(file.size, size);
  assert.equal(file.sha512, sha512);
  if (manifest.path) assert.equal(manifest.path, name);
  if (manifest.sha512) assert.equal(manifest.sha512, sha512);
}

async function digest(file, algorithm, encoding) {
  const hash = createHash(algorithm);
  for await (const chunk of createReadStream(file)) hash.update(chunk);
  return hash.digest(encoding);
}

async function verify() {
  const version = process.env.MULTICA_DESKTOP_VERSION;
  const dist = resolve("apps/desktop/dist");
  const resources = join(dist, "win-unpacked", "resources");
  const cliPath = join(resources, "app.asar.unpacked", "resources", "bin", "multica.exe");
  const installer = `multica-desktop-${version}-windows-x64.exe`;
  const archive = `multica-cli-${version}-windows-amd64.zip`;
  const files = [installer, installer + ".blockmap", "latest.yml", archive];
  for (const name of files) assert.ok(statSync(join(dist, name)).size > 0, name);
  validateWindowsRelease({
    version,
    feed: parse(readFileSync(join(resources, "app-update.yml"), "utf8")),
    manifest: parse(readFileSync(join(dist, "latest.yml"), "utf8")),
    cli: JSON.parse(execFileSync(cliPath, ["version", "--output", "json"], { encoding: "utf8" })),
    commit: process.env.GITHUB_SHA,
    size: statSync(join(dist, installer)).size,
    sha512: await digest(join(dist, installer), "sha512", "base64"),
  });
  const lines = await Promise.all(files.map(async (name) =>
    `${await digest(join(dist, name), "sha256", "hex")}  ${name}\n`));
  writeFileSync(join(dist, "checksums.txt"), lines.join(""));
}

if (import.meta.url === pathToFileURL(process.argv[1]).href) await verify();
