import { ALL_RELEASES_URL, DESKTOP_REPOSITORY } from "./desktop-release-urls";
import {
  hasCompleteAssetSet,
  parseReleaseAssets,
  parseReleaseAssetSizes,
  type DownloadAssets,
  type DownloadSizes,
  type GitHubAsset,
} from "./parse-release-assets";

export interface LatestRelease {
  version: string | null;
  publishedAt: string | null;
  htmlUrl: string | null;
  assets: DownloadAssets;
  sizes: DownloadSizes;
}

// A newer release can still be uploading. Query one page and choose the first
// complete Windows build without waiting for other platforms.
const GITHUB_RELEASES_URL =
  `https://api.github.com/repos/${DESKTOP_REPOSITORY}/releases?per_page=30`;

const REVALIDATE_SECONDS = 300;

// The homepage hero awaits this on a cold cache, so a GitHub that accepts
// the connection but never answers would hold the whole page. Past this,
// the page renders with the empty release instead.
export const RELEASE_TIMEOUT_MS = 3000;

interface GitHubReleasePayload {
  tag_name?: string;
  published_at?: string;
  prerelease?: boolean;
  draft?: boolean;
  assets?: GitHubAsset[];
}

export async function fetchLatestRelease(): Promise<LatestRelease> {
  const headers: Record<string, string> = {
    Accept: "application/vnd.github+json",
    "X-GitHub-Api-Version": "2022-11-28",
  };
  // Optional PAT for local development and self-hosted deploys where
  // the shared outbound IP keeps hitting the 60-requests/hour
  // unauthenticated limit. Vercel's fetch cache is shared across all
  // regions so production rarely needs this — but the env var lets
  // anyone running the site locally avoid the rate-limit dance. Never
  // prefix this with `NEXT_PUBLIC_`; the token must stay server-side.
  const token = process.env.GITHUB_TOKEN;
  if (token) {
    headers.Authorization = `Bearer ${token}`;
  }

  const controller = new AbortController();
  const timer = setTimeout(
    () => controller.abort(new Error(`GitHub API timed out after ${RELEASE_TIMEOUT_MS}ms`)),
    RELEASE_TIMEOUT_MS,
  );
  try {
    const res = await fetch(GITHUB_RELEASES_URL, {
      next: { revalidate: REVALIDATE_SECONDS },
      headers,
      redirect: "error",
      signal: controller.signal,
    });
    if (!res.ok) {
      throw new Error(`GitHub API responded ${res.status}`);
    }
    const data = (await res.json()) as GitHubReleasePayload[];

    for (const release of data) {
      const tag = release?.tag_name;
      if (
        release?.prerelease || release?.draft || !Array.isArray(release?.assets) ||
        typeof tag !== "string" || !/^v\d+\.\d+\.\d+$/.test(tag)
      ) continue;

      // Only offer files from this repository and tag. A stale installer
      // from another build must not be paired with this update manifest.
      const prefix = `multica-desktop-${tag.slice(1)}-`;
      const files = release.assets.filter((file) =>
        typeof file?.name === "string" &&
        (file.name === "latest.yml" || file.name.startsWith(prefix)) &&
        (file.state === undefined || file.state === "uploaded") &&
        (file.size === undefined || file.size > 0) &&
        file.browser_download_url === `${ALL_RELEASES_URL}/download/${tag}/${file.name}`
      );
      if (!hasCompleteAssetSet(files)) continue;

      return {
        version: tag,
        publishedAt: release.published_at ?? null,
        htmlUrl: `${ALL_RELEASES_URL}/tag/${tag}`,
        assets: parseReleaseAssets(files),
        sizes: parseReleaseAssetSizes(files),
      };
    }
    return emptyRelease();
  } catch (err) {
    console.warn("[download] fetchLatestRelease failed:", err);
    return emptyRelease();
  } finally {
    clearTimeout(timer);
  }
}

function emptyRelease(): LatestRelease {
  return {
    version: null,
    publishedAt: null,
    htmlUrl: null,
    assets: {},
    sizes: {},
  };
}
