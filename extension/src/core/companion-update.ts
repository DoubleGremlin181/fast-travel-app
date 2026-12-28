/**
 * Tells the Local Search settings screen when a newer companion exists.
 *
 * The companion never checks for updates by itself, and a program with no
 * window is easy to forget, so the extension looks — at most once a day, and
 * only while that settings screen is open with a connected companion.
 */

import { compareVersions } from "./update-check.js";

export const COMPANION_RELEASES_API_URL =
  "https://api.github.com/repos/DoubleGremlin181/fast-travel-app/releases?per_page=100";

export const COMPANION_LATEST_KEY = "fast-travel-companion-latest";
const CHECK_INTERVAL_MS = 24 * 60 * 60 * 1000;
const TAG_PREFIX = "companion-v";

interface ReleaseLike {
  tag_name?: unknown;
  draft?: unknown;
  prerelease?: unknown;
}

/**
 * The highest companion version in a GitHub release list, or null. Companion
 * releases share the list with app releases (tags like "v2.3.3"), so
 * "latest" cannot be used. Drafts, prereleases and odd tags are ignored.
 */
export function latestCompanionVersion(releases: unknown): string | null {
  if (!Array.isArray(releases)) return null;
  let best: string | null = null;
  for (const r of releases as ReleaseLike[]) {
    if (!r || r.draft === true || r.prerelease === true) continue;
    if (typeof r.tag_name !== "string" || !r.tag_name.startsWith(TAG_PREFIX)) continue;
    const v = r.tag_name.slice(TAG_PREFIX.length);
    if (!/^\d+(\.\d+){0,2}$/.test(v)) continue;
    if (best === null || compareVersions(v, best) > 0) best = v;
  }
  return best;
}

/** True when `latest` is a newer version than the companion's `current`. */
export function isCompanionOutdated(current: string, latest: string | null): boolean {
  if (latest === null) return false;
  // A development build ("dev", "ci") has no version to compare: say nothing.
  if (!/^\d+(\.\d+){0,2}/.test(current)) return false;
  return compareVersions(latest, current) > 0;
}

/**
 * The newest published companion version, from a cached answer when it is
 * less than a day old. Returns null when it cannot be determined; never throws.
 */
export async function newestCompanionVersion(now = Date.now()): Promise<string | null> {
  try {
    const stored = (await chrome.storage.local.get(COMPANION_LATEST_KEY))[COMPANION_LATEST_KEY] as
      | { version: string | null; checkedAt: number }
      | undefined;
    if (stored && now - stored.checkedAt < CHECK_INTERVAL_MS) return stored.version;

    const res = await fetch(COMPANION_RELEASES_API_URL, { headers: { Accept: "application/vnd.github+json" } });
    if (!res.ok) return stored?.version ?? null;
    const version = latestCompanionVersion(await res.json());
    await chrome.storage.local.set({ [COMPANION_LATEST_KEY]: { version, checkedAt: now } });
    return version;
  } catch {
    return null;
  }
}
