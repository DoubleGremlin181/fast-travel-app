import { describe, it, expect, afterEach } from "vitest";
import {
  latestCompanionVersion,
  isCompanionOutdated,
  newestCompanionVersion,
  COMPANION_LATEST_KEY,
} from "../../src/core/companion-update.js";
import { installMockStorage } from "./helpers/mock-storage.js";

describe("latestCompanionVersion", () => {
  it("picks the highest companion tag among app releases", () => {
    const releases = [
      { tag_name: "v2.4.0" },
      { tag_name: "companion-v1.2.0" },
      { tag_name: "companion-v1.10.0" },
      { tag_name: "companion-v9.0.0", prerelease: true },
      { tag_name: "companion-v8.0.0", draft: true },
      { tag_name: "companion-vnext" },
      { tag_name: 42 },
      null,
    ];
    expect(latestCompanionVersion(releases)).toBe("1.10.0");
  });

  it("returns null when there is none or the payload is not a list", () => {
    expect(latestCompanionVersion([{ tag_name: "v2.4.0" }])).toBeNull();
    expect(latestCompanionVersion({ message: "rate limited" })).toBeNull();
  });
});

describe("isCompanionOutdated", () => {
  it("compares numerically and stays quiet for development builds", () => {
    expect(isCompanionOutdated("1.9.0", "1.10.0")).toBe(true);
    expect(isCompanionOutdated("1.10.0", "1.10.0")).toBe(false);
    expect(isCompanionOutdated("2.0.0", "1.10.0")).toBe(false);
    expect(isCompanionOutdated("dev", "1.10.0")).toBe(false);
    expect(isCompanionOutdated("1.0.0", null)).toBe(false);
  });
});

describe("newestCompanionVersion", () => {
  afterEach(() => {
    delete (globalThis as unknown as Record<string, unknown>).fetch;
  });

  it("asks GitHub once, then answers from the cache for a day", async () => {
    installMockStorage();
    let calls = 0;
    (globalThis as unknown as { fetch: unknown }).fetch = async () => {
      calls++;
      return new Response(JSON.stringify([{ tag_name: "companion-v1.3.0" }]), { status: 200 });
    };
    const t0 = 1_700_000_000_000;
    expect(await newestCompanionVersion(t0)).toBe("1.3.0");
    expect(await newestCompanionVersion(t0 + 60_000)).toBe("1.3.0");
    expect(calls).toBe(1);
    expect(await newestCompanionVersion(t0 + 25 * 60 * 60 * 1000)).toBe("1.3.0");
    expect(calls).toBe(2);
  });

  it("never throws: offline or rate-limited means unknown", async () => {
    installMockStorage();
    (globalThis as unknown as { fetch: unknown }).fetch = async () => {
      throw new Error("offline");
    };
    expect(await newestCompanionVersion()).toBeNull();
    (globalThis as unknown as { fetch: unknown }).fetch = async () => new Response("{}", { status: 403 });
    expect(await newestCompanionVersion()).toBeNull();
  });

  it("uses the stored value when the cache is fresh", async () => {
    installMockStorage({ [COMPANION_LATEST_KEY]: { version: "2.0.0", checkedAt: 1000 } });
    (globalThis as unknown as { fetch: unknown }).fetch = async () => {
      throw new Error("must not be called");
    };
    expect(await newestCompanionVersion(2000)).toBe("2.0.0");
  });
});
