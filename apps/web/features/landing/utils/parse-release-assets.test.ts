// @vitest-environment node
import { describe, expect, it } from "vitest";
import { hasCompleteAssetSet, parseReleaseAssetSizes, parseReleaseAssets } from "./parse-release-assets";

function asset(name: string) {
  return {
    name,
    browser_download_url: `https://github.test/releases/${name}`,
  };
}

describe("parseReleaseAssets", () => {
  it("keeps both Apple Silicon and Intel macOS installers", () => {
    const assets = parseReleaseAssets([
      asset("multica-desktop-0.4.2-mac-arm64.dmg"),
      asset("multica-desktop-0.4.2-mac-arm64.zip"),
      asset("multica-desktop-0.4.2-mac-x64.dmg"),
      asset("multica-desktop-0.4.2-mac-x64.zip"),
      asset("multica-desktop-0.4.2-mac-x64.dmg.blockmap"),
      asset("latest-x64-mac.yml"),
    ]);

    expect(assets).toEqual({
      macArm64Dmg:
        "https://github.test/releases/multica-desktop-0.4.2-mac-arm64.dmg",
      macArm64Zip:
        "https://github.test/releases/multica-desktop-0.4.2-mac-arm64.zip",
      macX64Dmg:
        "https://github.test/releases/multica-desktop-0.4.2-mac-x64.dmg",
      macX64Zip:
        "https://github.test/releases/multica-desktop-0.4.2-mac-x64.zip",
    });
  });
});

describe("hasCompleteAssetSet", () => {
  const installer = asset("multica-desktop-1.0.123-windows-x64.exe");
  const manifest = asset("latest.yml");

  it("needs only the Windows x64 installer and its update manifest", () => {
    expect(hasCompleteAssetSet([installer, manifest])).toBe(true);
  });

  it("rejects partial uploads, other platforms and auxiliary files", () => {
    expect(hasCompleteAssetSet([])).toBe(false);
    expect(hasCompleteAssetSet([installer])).toBe(false);
    expect(hasCompleteAssetSet([manifest])).toBe(false);
    expect(hasCompleteAssetSet([installer, asset("latest-mac.yml")])).toBe(false);
    expect(hasCompleteAssetSet([
      manifest,
      asset("multica-desktop-1.0.123-windows-arm64.exe"),
      asset(installer.name + ".blockmap"),
    ])).toBe(false);
  });
});

describe("parseReleaseAssetSizes", () => {
  it("keys sizes like the asset map and skips auxiliary files", () => {
    const sizes = parseReleaseAssetSizes([
      { ...asset("multica-desktop-0.8.1-mac-arm64.dmg"), size: 248_000_000 },
      { ...asset("multica-desktop-0.8.1-linux-x86_64.AppImage"), size: 249_000_000 },
      { ...asset("multica-desktop-0.8.1-mac-arm64.dmg.blockmap"), size: 260_000 },
      asset("multica-desktop-0.8.1-windows-x64.exe"),
    ]);

    expect(sizes).toEqual({ macArm64Dmg: 248_000_000, linuxAmd64AppImage: 249_000_000 });
  });
});
