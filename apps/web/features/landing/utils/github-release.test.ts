// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { fetchLatestRelease, RELEASE_TIMEOUT_MS } from "./github-release";

const RELEASES = "https://github.com/youxiurui/multica/releases";

function release(version: string) {
  const tag = `v${version}`;
  const assets = [`multica-desktop-${version}-windows-x64.exe`, "latest.yml"].map((name) => ({
    name,
    state: "uploaded",
    size: 12345,
    browser_download_url: `${RELEASES}/download/${tag}/${name}`,
  }));
  return { tag_name: tag, published_at: "2026-08-17T10:00:00Z", assets };
}

function mockFetchWithReleases(releases: unknown[]) {
  const fetchMock = vi.fn().mockResolvedValue(
    new Response(JSON.stringify(releases), {
      status: 200,
      headers: { "Content-Type": "application/json" },
    }),
  );
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("fetchLatestRelease", () => {
  it("queries the fork and accepts Windows x64 with its update manifest alone", async () => {
    const latest = release("1.0.123");
    const fetchMock = mockFetchWithReleases([latest, release("1.0.122")]);

    expect(await fetchLatestRelease()).toEqual({
      version: "v1.0.123",
      publishedAt: latest.published_at,
      htmlUrl: `${RELEASES}/tag/v1.0.123`,
      assets: { winX64Exe: `${RELEASES}/download/v1.0.123/multica-desktop-1.0.123-windows-x64.exe` },
      sizes: { winX64Exe: 12345 },
    });
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(fetchMock).toHaveBeenCalledWith(
      "https://api.github.com/repos/youxiurui/multica/releases?per_page=30",
      expect.objectContaining({ redirect: "error" }),
    );
  });

  it("steps back past missing installers and manifests without combining releases", async () => {
    const installerOnly = release("1.0.3");
    installerOnly.assets.pop();
    const manifestOnly = release("1.0.2");
    manifestOnly.assets.shift();
    mockFetchWithReleases([installerOnly, manifestOnly, release("1.0.1")]);

    const result = await fetchLatestRelease();
    expect(result.version).toBe("v1.0.1");
    expect(result.htmlUrl).toBe(`${RELEASES}/tag/v1.0.1`);
    expect(result.assets.winX64Exe).toContain("/v1.0.1/");
  });

  it("never offers a partial build when no complete release exists", async () => {
    const incomplete = release("1.0.2");
    incomplete.assets.pop();
    const uploading = release("1.0.1");
    uploading.assets[1]!.state = "starter";
    mockFetchWithReleases([incomplete, uploading]);

    expect(await fetchLatestRelease()).toMatchObject({ version: null, assets: {}, sizes: {} });
  });

  it("ignores drafts, prereleases, mismatched installer versions and foreign URLs", async () => {
    const foreign = release("1.0.3");
    foreign.assets[0]!.browser_download_url = "https://example.org/setup.exe";
    const mismatched = release("1.0.2");
    const installer = mismatched.assets[0]!;
    installer.name = "multica-desktop-1.0.111-windows-x64.exe";
    installer.browser_download_url = `${RELEASES}/download/v1.0.2/${installer.name}`;
    mockFetchWithReleases([
      { ...release("1.0.5"), prerelease: true },
      { ...release("1.0.4"), draft: true },
      foreign,
      mismatched,
      { ...release("1.0.1"), html_url: "https://example.org/releases" },
    ]);

    const result = await fetchLatestRelease();
    expect(result.version).toBe("v1.0.1");
    expect(result.htmlUrl).toBe(`${RELEASES}/tag/v1.0.1`);
  });

  it("returns an empty release shape when the API errors", async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      new Response("rate limited", { status: 403 }),
    );
    vi.stubGlobal("fetch", fetchMock);
    const warnSpy = vi.spyOn(console, "warn").mockImplementation(() => {});

    const result = await fetchLatestRelease();
    expect(result).toEqual({
      version: null,
      publishedAt: null,
      htmlUrl: null,
      assets: {},
      sizes: {},
    });
    expect(warnSpy).toHaveBeenCalled();
  });

  // The homepage awaits this on a cold cache; a GitHub that accepts the
  // connection and then stalls must not hold the page.
  it("gives up on a stalled request and returns the empty release", async () => {
    vi.useFakeTimers();
    try {
      const fetchMock = vi.fn(
        (_url: string, init: RequestInit) =>
          new Promise<Response>((_resolve, reject) => {
            init.signal?.addEventListener("abort", () => reject(init.signal?.reason));
          }),
      );
      vi.stubGlobal("fetch", fetchMock);
      const warnSpy = vi.spyOn(console, "warn").mockImplementation(() => {});

      const pending = fetchLatestRelease();
      await vi.advanceTimersByTimeAsync(RELEASE_TIMEOUT_MS);

      await expect(pending).resolves.toMatchObject({ version: null, assets: {} });
      expect(warnSpy).toHaveBeenCalled();
    } finally {
      vi.useRealTimers();
    }
  });

  it("gives up when the response body stalls after the headers arrive", async () => {
    vi.useFakeTimers();
    try {
      const fetchMock = vi.fn(async (_url: string, init: RequestInit) => {
        const body = new ReadableStream({
          start(controller) {
            init.signal?.addEventListener("abort", () => controller.error(init.signal?.reason));
          },
        });
        return new Response(body, { status: 200 });
      });
      vi.stubGlobal("fetch", fetchMock);
      vi.spyOn(console, "warn").mockImplementation(() => {});

      const pending = fetchLatestRelease();
      await vi.advanceTimersByTimeAsync(RELEASE_TIMEOUT_MS);

      await expect(pending).resolves.toMatchObject({ version: null, assets: {} });
    } finally {
      vi.useRealTimers();
    }
  });

  it("returns an empty release when the fork has no releases", async () => {
    mockFetchWithReleases([]);
    const result = await fetchLatestRelease();
    expect(result.version).toBeNull();
    expect(result.assets).toEqual({});
  });
});
