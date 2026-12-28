import { render, screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { createEnDict } from "../../i18n/en";
import { AllPlatforms } from "./all-platforms";
import { DownloadHero } from "./hero";

vi.mock("next/navigation", () => ({ useRouter: () => ({ push: vi.fn() }) }));
vi.mock("../../i18n", () => ({ useLocale: () => ({ t: { download: createEnDict().download } }) }));

const ASSETS = {
  macArm64Dmg: "https://downloads.test/mac-arm64.dmg",
  macArm64Zip: "https://downloads.test/mac-arm64.zip",
  macX64Dmg: "https://downloads.test/mac-x64.dmg",
  macX64Zip: "https://downloads.test/mac-x64.zip",
};

function row(arch: string) {
  return screen.getByText(arch).closest("li")!;
}

describe("AllPlatforms", () => {
  it("links the release history to the same fork as the Windows installer", () => {
    const releases = "https://github.com/youxiurui/multica/releases";
    const installer = `${releases}/download/v1.0.123/multica-desktop-1.0.123-windows-x64.exe`;
    render(<AllPlatforms assets={{ winX64Exe: installer }} current="winX64Exe" />);

    expect(screen.getByRole("link", { name: "All releases" })).toHaveAttribute("href", releases);
    expect(screen.getByRole("link", { name: ".exe" })).toHaveAttribute("href", installer);
  });

  it("links to the fork when no Windows build is available", () => {
    render(
      <DownloadHero
        detected={{ os: "windows", arch: "x64", archConfident: true }}
        release={{ version: null, publishedAt: null, htmlUrl: null, assets: {}, sizes: {} }}
        onStart={vi.fn()}
      />,
    );

    expect(screen.getByRole("link", { name: /Version unavailable/ })).toHaveAttribute(
      "href",
      "https://github.com/youxiurui/multica/releases",
    );
    expect(screen.queryByRole("link", { name: ".exe" })).toBeNull();
  });

  it("lists Intel macOS downloads separately from Apple Silicon", () => {
    render(<AllPlatforms assets={ASSETS} />);

    const intel = within(row("Intel"));
    expect(intel.getByRole("link", { name: ".dmg" })).toHaveAttribute("href", ASSETS.macX64Dmg);
    expect(intel.getByRole("link", { name: ".zip" })).toHaveAttribute("href", ASSETS.macX64Zip);
  });

  it("marks the visitor's platform and disables formats the release lacks", () => {
    render(<AllPlatforms assets={ASSETS} current="macArm64Dmg" />);

    expect(within(row("Apple Silicon")).getByText("This computer")).toBeInTheDocument();
    expect(within(row("Intel")).queryByText("This computer")).toBeNull();
    const windows = screen.getAllByText("Windows")[0]!.closest("li")!;
    expect(within(windows).queryByRole("link")).toBeNull();
  });
});
