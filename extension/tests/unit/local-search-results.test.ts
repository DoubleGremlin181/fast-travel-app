/**
 * Unit tests for the pure helpers in newtab/local-search-results.ts.
 *
 * Covers:
 *   - shouldInterceptLocalSearch: all guard conditions
 *   - buildSearchRequest: correct field mapping from prefs + query
 *   - navDown / navUp: index arithmetic at all boundary conditions
 *
 * No DOM or chrome.storage interaction — all helpers under test are pure
 * functions that take data and return a value.
 */

import { describe, it, expect, beforeEach, afterEach, vi } from "vitest";
import {
  shouldInterceptLocalSearch,
  buildSearchRequest,
  navDown,
  navUp,
  formatDate,
  hasMore,
  nextPage,
  appendResults,
  resetResults,
  footerText,
  footerTitle,
  sizeLabel,
  emptyResultsMessage,
} from "../../src/newtab/local-search-results.js";
import type { FileResult } from "../../src/core/companion-types.js";
import type { LocalSearchPrefs } from "../../src/core/local-search-store.js";
import type { FastTravelConfig } from "../../src/core/types.js";
import { installMockStorage } from "./helpers/mock-storage.js";

// ── Fixtures ──────────────────────────────────────────────────────────────────

const PREFS_ENABLED: LocalSearchPrefs = {
  enabled: true,
  token: "tok-abc",
  port: 7333,
  queryMode: "simple",
  sort: { field: "relevance", dir: "desc" },
  filters: {},
  view: "list",
};

const PREFS_DISABLED: LocalSearchPrefs = {
  ...PREFS_ENABLED,
  enabled: false,
};

const PREFS_UNPAIRED: LocalSearchPrefs = {
  ...PREFS_ENABLED,
  token: undefined,
};

/** Config with no commands (no "s" trigger). */
function makeConfig(triggers: string[] = []): FastTravelConfig {
  return {
    version: 2,
    defaultCommand: "g",
    groups: [
      {
        id: "g1",
        name: "General",
        commands: triggers.map((t, i) => ({
          id: `cmd-${i}`,
          triggers: [t],
          name: `Command ${t}`,
          type: "standard" as const,
          routes: [],
        })),
      },
    ],
    ignoreList: [],
  };
}

const CONFIG_NO_S = makeConfig(["g", "yt", "gh"]);
const CONFIG_WITH_S = makeConfig(["g", "s", "gh"]);

// ── shouldInterceptLocalSearch ────────────────────────────────────────────────

describe("shouldInterceptLocalSearch", () => {
  beforeEach(() => {
    installMockStorage();
  });

  // -- Positive cases --------------------------------------------------------

  it("intercepts 's' with no query", () => {
    const result = shouldInterceptLocalSearch("s", PREFS_ENABLED, CONFIG_NO_S);
    expect(result.intercept).toBe(true);
    if (result.intercept) expect(result.query).toBe("");
  });

  it("intercepts 's query' and extracts the trimmed query", () => {
    const result = shouldInterceptLocalSearch("s hello world", PREFS_ENABLED, CONFIG_NO_S);
    expect(result.intercept).toBe(true);
    if (result.intercept) expect(result.query).toBe("hello world");
  });

  it("intercepts 's  leading-spaces-in-query' trimming the query", () => {
    const result = shouldInterceptLocalSearch("s   my query  ", PREFS_ENABLED, CONFIG_NO_S);
    expect(result.intercept).toBe(true);
    // The raw match captures "my query  " from after "s   ", then we trim
    if (result.intercept) expect(result.query).toBe("my query");
  });

  it("intercepts 'S query' (case-insensitive trigger matching)", () => {
    const result = shouldInterceptLocalSearch("S report", PREFS_ENABLED, CONFIG_NO_S);
    expect(result.intercept).toBe(true);
    if (result.intercept) expect(result.query).toBe("report");
  });

  // -- Guard: disabled -------------------------------------------------------

  it("does NOT intercept when prefs.enabled is false", () => {
    const result = shouldInterceptLocalSearch("s query", PREFS_DISABLED, CONFIG_NO_S);
    expect(result.intercept).toBe(false);
  });

  // -- Guard: unpaired -------------------------------------------------------

  it("does NOT intercept when prefs.token is absent (unpaired)", () => {
    const result = shouldInterceptLocalSearch("s query", PREFS_UNPAIRED, CONFIG_NO_S);
    expect(result.intercept).toBe(false);
  });

  it("does NOT intercept when prefs.token is empty string (treated as absent via falsy check)", () => {
    const prefs: LocalSearchPrefs = { ...PREFS_ENABLED, token: "" };
    const result = shouldInterceptLocalSearch("s query", prefs, CONFIG_NO_S);
    expect(result.intercept).toBe(false);
  });

  // -- Guard: config has "s" -------------------------------------------------

  it("does NOT intercept when config defines 's' trigger (config command wins)", () => {
    const result = shouldInterceptLocalSearch("s query", PREFS_ENABLED, CONFIG_WITH_S);
    expect(result.intercept).toBe(false);
  });

  it("does NOT intercept when config defines 'S' (uppercase — buildTriggerMap lowercases)", () => {
    const cfg = makeConfig(["g", "gh"]);
    cfg.groups[0].commands!.push({
      id: "cmd-s",
      triggers: ["S"],
      name: "Stack Overflow",
      type: "standard",
      routes: [],
    });
    const result = shouldInterceptLocalSearch("s query", PREFS_ENABLED, cfg);
    expect(result.intercept).toBe(false);
  });

  // -- Guard: input doesn't match "s" command --------------------------------

  it("does NOT intercept for a non-'s' trigger (e.g. 'g query')", () => {
    const result = shouldInterceptLocalSearch("g query", PREFS_ENABLED, CONFIG_NO_S);
    expect(result.intercept).toBe(false);
  });

  it("does NOT intercept for 'search query' (starts with 's' but not the 's' command)", () => {
    const result = shouldInterceptLocalSearch("search docs", PREFS_ENABLED, CONFIG_NO_S);
    expect(result.intercept).toBe(false);
  });

  it("does NOT intercept for empty input", () => {
    const result = shouldInterceptLocalSearch("", PREFS_ENABLED, CONFIG_NO_S);
    expect(result.intercept).toBe(false);
  });

  it("does NOT intercept when all guards fail simultaneously (disabled + no token + config-s)", () => {
    const result = shouldInterceptLocalSearch("s query", PREFS_DISABLED, CONFIG_WITH_S);
    expect(result.intercept).toBe(false);
  });

  it("does NOT intercept for 'st query' (trigger is 'st', not 's')", () => {
    const result = shouldInterceptLocalSearch("st query", PREFS_ENABLED, CONFIG_NO_S);
    expect(result.intercept).toBe(false);
  });
});

// ── buildSearchRequest ────────────────────────────────────────────────────────

describe("buildSearchRequest", () => {
  it("maps query correctly", () => {
    const req = buildSearchRequest(PREFS_ENABLED, "my query", []);
    expect(req.query).toBe("my query");
  });

  it("maps queryMode from prefs", () => {
    const req = buildSearchRequest(PREFS_ENABLED, "q", []);
    expect(req.queryMode).toBe("simple");
  });

  it("maps queryMode wildcard when prefs say wildcard", () => {
    const prefs: LocalSearchPrefs = { ...PREFS_ENABLED, queryMode: "wildcard" };
    const req = buildSearchRequest(prefs, "q", []);
    expect(req.queryMode).toBe("wildcard");
  });

  it("maps sort field and dir from prefs", () => {
    const req = buildSearchRequest(PREFS_ENABLED, "q", []);
    expect(req.sort).toEqual({ field: "relevance", dir: "desc" });
  });

  it("maps non-default sort correctly", () => {
    const prefs: LocalSearchPrefs = {
      ...PREFS_ENABLED,
      sort: { field: "modified", dir: "asc" },
    };
    const req = buildSearchRequest(prefs, "q", []);
    expect(req.sort).toEqual({ field: "modified", dir: "asc" });
  });

  it("maps filters from prefs", () => {
    const prefs: LocalSearchPrefs = {
      ...PREFS_ENABLED,
      filters: { types: ["document", "image"], titleOnly: true },
    };
    const req = buildSearchRequest(prefs, "q", []);
    expect(req.filters).toEqual({ types: ["document", "image"], titleOnly: true });
  });

  it("always sets page=0", () => {
    const req = buildSearchRequest(PREFS_ENABLED, "q", []);
    expect(req.page).toBe(0);
  });

  it("always sets pageSize=50", () => {
    const req = buildSearchRequest(PREFS_ENABLED, "q", []);
    expect(req.pageSize).toBe(50);
  });

  it("omits history field when recentlyOpened is empty", () => {
    const req = buildSearchRequest(PREFS_ENABLED, "q", []);
    expect(req.history).toBeUndefined();
  });

  it("passes recentlyOpened as history when non-empty", () => {
    const recent = ["id-1", "id-2", "id-3"];
    const req = buildSearchRequest(PREFS_ENABLED, "q", recent);
    expect(req.history).toEqual(recent);
  });

  it("uses empty recentlyOpened by default (no third arg)", () => {
    const req = buildSearchRequest(PREFS_ENABLED, "q");
    expect(req.history).toBeUndefined();
  });

  // Extended filter fields (Phase 3b)

  it("carries pathPrefix from prefs.filters when set", () => {
    const prefs: LocalSearchPrefs = {
      ...PREFS_ENABLED,
      filters: { pathPrefix: "/home/user/Documents" },
    };
    const req = buildSearchRequest(prefs, "q", []);
    expect(req.filters.pathPrefix).toBe("/home/user/Documents");
  });

  it("carries modifiedRange from prefs.filters when set (epoch ms)", () => {
    const range = { from: 1_700_000_000_000 };
    const prefs: LocalSearchPrefs = {
      ...PREFS_ENABLED,
      filters: { modifiedRange: range },
    };
    const req = buildSearchRequest(prefs, "q", []);
    expect(req.filters.modifiedRange).toEqual(range);
  });

  it("carries createdRange from prefs.filters when set (epoch ms)", () => {
    const range = { from: 1_680_000_000_000, to: 1_700_000_000_000 };
    const prefs: LocalSearchPrefs = {
      ...PREFS_ENABLED,
      filters: { createdRange: range },
    };
    const req = buildSearchRequest(prefs, "q", []);
    expect(req.filters.createdRange).toEqual(range);
  });

  it("omits pathPrefix from filters when not set in prefs", () => {
    const req = buildSearchRequest(PREFS_ENABLED, "q", []);
    expect(req.filters.pathPrefix).toBeUndefined();
  });

  it("omits modifiedRange from filters when not set in prefs", () => {
    const req = buildSearchRequest(PREFS_ENABLED, "q", []);
    expect(req.filters.modifiedRange).toBeUndefined();
  });

  it("carries all extended filter fields simultaneously", () => {
    const modRange = { from: 1_690_000_000_000 };
    const crRange = { from: 1_680_000_000_000 };
    const prefs: LocalSearchPrefs = {
      ...PREFS_ENABLED,
      filters: {
        types: ["document"],
        pathPrefix: "/home/user",
        modifiedRange: modRange,
        createdRange: crRange,
        titleOnly: true,
      },
    };
    const req = buildSearchRequest(prefs, "q", []);
    expect(req.filters.types).toEqual(["document"]);
    expect(req.filters.pathPrefix).toBe("/home/user");
    expect(req.filters.modifiedRange).toEqual(modRange);
    expect(req.filters.createdRange).toEqual(crRange);
    expect(req.filters.titleOnly).toBe(true);
  });

  // caseSensitive + exactPhrase (Phase 6b)

  it("includes caseSensitive: false when prefs use the default", () => {
    const prefs: LocalSearchPrefs = { ...PREFS_ENABLED, caseSensitive: false, exactPhrase: false };
    const req = buildSearchRequest(prefs, "q", []);
    expect(req.caseSensitive).toBe(false);
  });

  it("includes exactPhrase: false when prefs use the default", () => {
    const prefs: LocalSearchPrefs = { ...PREFS_ENABLED, caseSensitive: false, exactPhrase: false };
    const req = buildSearchRequest(prefs, "q", []);
    expect(req.exactPhrase).toBe(false);
  });

  it("passes caseSensitive: true from prefs", () => {
    const prefs: LocalSearchPrefs = { ...PREFS_ENABLED, caseSensitive: true, exactPhrase: false };
    const req = buildSearchRequest(prefs, "q", []);
    expect(req.caseSensitive).toBe(true);
  });

  it("passes exactPhrase: true from prefs", () => {
    const prefs: LocalSearchPrefs = { ...PREFS_ENABLED, caseSensitive: false, exactPhrase: true };
    const req = buildSearchRequest(prefs, "q", []);
    expect(req.exactPhrase).toBe(true);
  });

  it("passes both caseSensitive and exactPhrase simultaneously", () => {
    const prefs: LocalSearchPrefs = { ...PREFS_ENABLED, caseSensitive: true, exactPhrase: true };
    const req = buildSearchRequest(prefs, "q", []);
    expect(req.caseSensitive).toBe(true);
    expect(req.exactPhrase).toBe(true);
  });
});

// ── navDown ───────────────────────────────────────────────────────────────────

describe("navDown", () => {
  it("returns -1 when total is 0 (nothing to select)", () => {
    expect(navDown(-1, 0)).toBe(-1);
    expect(navDown(0, 0)).toBe(-1);
  });

  it("moves from -1 to 0 (first item) on first down", () => {
    expect(navDown(-1, 5)).toBe(0);
  });

  it("moves from 0 to 1", () => {
    expect(navDown(0, 5)).toBe(1);
  });

  it("moves from middle to next", () => {
    expect(navDown(2, 5)).toBe(3);
  });

  it("clamps at last item (index total-1)", () => {
    expect(navDown(4, 5)).toBe(4);
  });

  it("stays at last item if already there", () => {
    expect(navDown(4, 5)).toBe(4);
    expect(navDown(9, 10)).toBe(9);
  });

  it("works correctly with total=1", () => {
    expect(navDown(-1, 1)).toBe(0);
    expect(navDown(0, 1)).toBe(0); // clamp at 0
  });
});

// ── navUp ─────────────────────────────────────────────────────────────────────

describe("navUp", () => {
  it("returns -1 when total is 0", () => {
    expect(navUp(-1, 0)).toBe(-1);
    expect(navUp(2, 0)).toBe(-1);
  });

  it("moves from 1 to 0", () => {
    expect(navUp(1, 5)).toBe(0);
  });

  it("moves from middle to previous", () => {
    expect(navUp(3, 5)).toBe(2);
  });

  it("moves from 0 to -1 (deselects — above the list)", () => {
    expect(navUp(0, 5)).toBe(-1);
  });

  it("stays at -1 when already deselected", () => {
    expect(navUp(-1, 5)).toBe(-1);
  });

  it("moves from last item upward", () => {
    expect(navUp(4, 5)).toBe(3);
  });

  it("works correctly with total=1", () => {
    expect(navUp(0, 1)).toBe(-1);
    expect(navUp(-1, 1)).toBe(-1);
  });
});

// ── buildSearchRequest — page parameter ───────────────────────────────────────

describe("buildSearchRequest — page parameter", () => {
  it("defaults to page=0 when page arg is omitted", () => {
    const req = buildSearchRequest(PREFS_ENABLED, "q");
    expect(req.page).toBe(0);
  });

  it("passes explicit page=0", () => {
    const req = buildSearchRequest(PREFS_ENABLED, "q", [], 0);
    expect(req.page).toBe(0);
  });

  it("passes explicit page=1 for the second page", () => {
    const req = buildSearchRequest(PREFS_ENABLED, "q", [], 1);
    expect(req.page).toBe(1);
  });

  it("passes explicit page=5", () => {
    const req = buildSearchRequest(PREFS_ENABLED, "q", [], 5);
    expect(req.page).toBe(5);
  });

  it("pageSize is always 50 regardless of page", () => {
    const req = buildSearchRequest(PREFS_ENABLED, "q", [], 3);
    expect(req.pageSize).toBe(50);
  });
});

// ── hasMore ───────────────────────────────────────────────────────────────────

describe("hasMore", () => {
  it("returns false when loaded === total (all loaded)", () => {
    expect(hasMore(50, 50)).toBe(false);
  });

  it("returns false when loaded > total (shouldn't happen, but safe)", () => {
    expect(hasMore(55, 50)).toBe(false);
  });

  it("returns true when loaded < total", () => {
    expect(hasMore(50, 100)).toBe(true);
  });

  it("returns false when both are 0 (no results)", () => {
    expect(hasMore(0, 0)).toBe(false);
  });

  it("returns true when loaded=0 and total>0 (nothing loaded yet)", () => {
    expect(hasMore(0, 1)).toBe(true);
  });

  it("returns true for partial first page (50 of 200)", () => {
    expect(hasMore(50, 200)).toBe(true);
  });

  it("returns false at exact boundary (loaded === total)", () => {
    expect(hasMore(1, 1)).toBe(false);
    expect(hasMore(200, 200)).toBe(false);
  });
});

// ── nextPage ──────────────────────────────────────────────────────────────────

describe("nextPage", () => {
  it("returns 1 when current is 0 (first page → second page)", () => {
    expect(nextPage(0)).toBe(1);
  });

  it("returns 2 when current is 1", () => {
    expect(nextPage(1)).toBe(2);
  });

  it("returns current + 1 for arbitrary pages", () => {
    expect(nextPage(5)).toBe(6);
    expect(nextPage(99)).toBe(100);
  });
});

// ── appendResults ─────────────────────────────────────────────────────────────

function makeFile(id: string): FileResult {
  return {
    id,
    name: `${id}.txt`,
    path: `/files/${id}.txt`,
    dir: "/files",
    ext: "txt",
    mime: "text/plain",
    type: "document",
    size: 1024,
    createdAt: 1_700_000_000_000,
    modifiedAt: 1_700_000_000_000,
    score: 1,
  };
}

describe("appendResults", () => {
  it("appends next results to prev", () => {
    const prev = [makeFile("a"), makeFile("b")];
    const next = [makeFile("c"), makeFile("d")];
    const result = appendResults(prev, next);
    expect(result.map((f) => f.id)).toEqual(["a", "b", "c", "d"]);
  });

  it("does not mutate the prev array", () => {
    const prev = [makeFile("a")];
    const next = [makeFile("b")];
    appendResults(prev, next);
    expect(prev).toHaveLength(1);
  });

  it("handles empty prev", () => {
    const next = [makeFile("a")];
    const result = appendResults([], next);
    expect(result).toEqual(next);
  });

  it("handles empty next", () => {
    const prev = [makeFile("a")];
    const result = appendResults(prev, []);
    expect(result).toEqual(prev);
    // Returns a new array, not the original
    expect(result).not.toBe(prev);
  });

  it("handles both empty", () => {
    expect(appendResults([], [])).toEqual([]);
  });

  it("preserves order: prev items come before next items", () => {
    const prev = [makeFile("x")];
    const next = [makeFile("y"), makeFile("z")];
    const result = appendResults(prev, next);
    expect(result[0].id).toBe("x");
    expect(result[1].id).toBe("y");
    expect(result[2].id).toBe("z");
  });
});

// ── resetResults ──────────────────────────────────────────────────────────────

describe("resetResults", () => {
  it("returns an empty array", () => {
    expect(resetResults()).toEqual([]);
  });

  it("each call returns a new empty array (not the same reference)", () => {
    const a = resetResults();
    const b = resetResults();
    expect(a).not.toBe(b);
  });

  it("return value has length 0", () => {
    expect(resetResults()).toHaveLength(0);
  });
});

// ── formatDate ────────────────────────────────────────────────────────────────

describe("formatDate", () => {
  it("returns '—' for ts=0 (unknown timestamp)", () => {
    expect(formatDate(0)).toBe("—");
  });

  it("returns 'just now' for a timestamp 30 seconds ago (ms)", () => {
    const ts = Date.now() - 30_000;
    expect(formatDate(ts)).toBe("just now");
  });

  it("returns 'Xd ago' for a timestamp a few days ago (ms) — not a 1970 date", () => {
    const threeDaysAgoMs = Date.now() - 3 * 24 * 60 * 60 * 1_000;
    const result = formatDate(threeDaysAgoMs);
    expect(result).toBe("3d ago");
  });

  it("returns a locale date string (not 1/1/1970) for a timestamp older than 7 days (ms)", () => {
    const tenDaysAgoMs = Date.now() - 10 * 24 * 60 * 60 * 1_000;
    const result = formatDate(tenDaysAgoMs);
    expect(result).not.toBe("1/1/1970");
    // Must contain the current year (or last year near year boundaries)
    const currentYear = new Date().getFullYear();
    const containsYear =
      result.includes(String(currentYear)) ||
      result.includes(String(currentYear - 1));
    expect(containsYear).toBe(true);
  });
});

// ── footerText / footerTitle ─────────────────────────────────────────────────

describe("footerText", () => {
  it("says how many of the total are shown", () => {
    expect(footerText(50, 800, false)).toBe("Showing 50 of 800 files");
  });

  it("adds '+' when the total is a lower bound (degraded / capped)", () => {
    expect(footerText(50, 800, true)).toBe("Showing 50 of 800+ files");
  });

  it("keeps the '+' when everything loaded so far is shown", () => {
    expect(footerText(50, 50, true)).toBe("Showing 50 of 50+ files");
  });

  it("collapses to 'all N' when every result is loaded", () => {
    expect(footerText(3, 3, false)).toBe("Showing all 3 files");
  });

  it("uses the singular for exactly one file", () => {
    expect(footerText(1, 1, false)).toBe("Showing 1 file");
  });

  it("contains no indexer name or jargon", () => {
    expect(footerText(50, 800, true)).not.toMatch(/best-effort|·/);
  });
});

describe("footerTitle", () => {
  it("names the indexer", () => {
    expect(footerTitle("Baloo", false)).toBe("Searched with Baloo");
  });

  it("explains the lower bound when degraded", () => {
    expect(footerTitle("plocate", true)).toMatch(/^Searched with plocate\. .*lower bound/);
  });
});

// ── sizeLabel ────────────────────────────────────────────────────────────────

describe("sizeLabel", () => {
  it("shows a dash for folders instead of '0 B'", () => {
    expect(sizeLabel({ type: "folder", size: 0 })).toBe("—");
    expect(sizeLabel({ type: "folder", size: 4096 })).toBe("—");
  });

  it("formats file sizes", () => {
    expect(sizeLabel({ type: "document", size: 0 })).toBe("0 B");
    expect(sizeLabel({ type: "document", size: 2048 })).toBe("2.0 KB");
  });
});

// ── emptyResultsMessage ──────────────────────────────────────────────────────

describe("emptyResultsMessage", () => {
  it("is the plain message when no filter is active", () => {
    expect(emptyResultsMessage("report", [])).toBe('No files match "report".');
  });

  it("names the active filters", () => {
    expect(emptyResultsMessage("report", ["Type: Image", "Match case"])).toBe(
      'No files match "report" with the current filters (Type: Image · Match case).',
    );
  });
});

// ── buildSearchRequest — relevance direction ─────────────────────────────────

describe("buildSearchRequest — relevance direction", () => {
  it("never sends ascending relevance (direction button is locked for it)", () => {
    const prefs: LocalSearchPrefs = { ...PREFS_ENABLED, sort: { field: "relevance", dir: "asc" } };
    expect(buildSearchRequest(prefs, "q").sort).toEqual({ field: "relevance", dir: "desc" });
  });
});

// ── DOM behaviour (minimal fake DOM — the suite runs in the node environment) ─

/**
 * Just enough of the DOM for local-search-results.ts + local-search-toolbar.ts:
 * element tree, attributes, classList, listeners and simple selectors
 * (#id, .class, tag). Not a general-purpose DOM.
 */
class FakeNode {
  parent: FakeEl | null = null;
  constructor(public text = "") {}
}

class FakeEl extends FakeNode {
  children: FakeNode[] = [];
  attrs: Record<string, string> = {};
  dataset: Record<string, string> = {};
  style: Record<string, string> = {};
  listeners: Record<string, Array<(e: unknown) => void>> = {};
  value = "";
  checked = false;
  disabled = false;
  tabIndex = 0;
  constructor(public tagName: string, private doc: FakeDoc) {
    super();
  }
  get id(): string { return this.attrs.id ?? ""; }
  set id(v: string) { this.attrs.id = v; }
  get className(): string { return this.attrs.class ?? ""; }
  set className(v: string) { this.attrs.class = v; }
  get title(): string { return this.attrs.title ?? ""; }
  set title(v: string) { this.attrs.title = v; }
  get classList() {
    const get = () => this.className.split(/\s+/).filter(Boolean);
    const set = (l: string[]) => { this.className = l.join(" "); };
    return {
      contains: (c: string) => get().includes(c),
      add: (c: string) => { if (!get().includes(c)) set([...get(), c]); },
      remove: (c: string) => set(get().filter((x) => x !== c)),
      toggle: (c: string, force?: boolean) => {
        const on = force ?? !get().includes(c);
        set(on ? [...get().filter((x) => x !== c), c] : get().filter((x) => x !== c));
        return on;
      },
    };
  }
  setAttribute(k: string, v: string): void { this.attrs[k] = String(v); }
  getAttribute(k: string): string | null { return this.attrs[k] ?? null; }
  removeAttribute(k: string): void { delete this.attrs[k]; }
  hasAttribute(k: string): boolean { return k in this.attrs; }
  appendChild<T extends FakeNode>(n: T): T {
    n.parent = this;
    this.children.push(n);
    return n;
  }
  replaceChildren(...nodes: FakeNode[]): void {
    this.children = [];
    for (const n of nodes) this.appendChild(n);
  }
  get textContent(): string {
    return this.children
      .map((c) => (c instanceof FakeEl ? c.textContent : c.text))
      .join("");
  }
  set textContent(v: string) { this.children = v ? [new FakeNode(v)] : []; }
  set innerHTML(_v: string) { /* icons only — ignored */ }
  addEventListener(type: string, fn: (e: unknown) => void): void {
    (this.listeners[type] ??= []).push(fn);
  }
  fire(type: string, extra: Record<string, unknown> = {}): void {
    const e = { type, target: this, preventDefault() {}, stopPropagation() {}, ...extra };
    for (const fn of this.listeners[type] ?? []) fn(e);
  }
  click(): void { this.fire("click"); }
  focus(): void { this.doc.activeElement = this; }
  select(): void {}
  scrollIntoView(): void {}
  all(): FakeEl[] {
    const out: FakeEl[] = [];
    for (const c of this.children) {
      if (c instanceof FakeEl) out.push(c, ...c.all());
    }
    return out;
  }
  matches(sel: string): boolean {
    if (sel.startsWith("#")) return this.id === sel.slice(1);
    if (sel.startsWith(".")) return this.classList.contains(sel.slice(1));
    return this.tagName === sel;
  }
  querySelectorAll(sel: string): FakeEl[] { return this.all().filter((e) => e.matches(sel)); }
  querySelector(sel: string): FakeEl | null { return this.querySelectorAll(sel)[0] ?? null; }
}

class FakeDoc {
  body = new FakeEl("body", this);
  activeElement: FakeEl | null = null;
  createElement(tag: string): FakeEl { return new FakeEl(tag, this); }
  createTextNode(text: string): FakeNode { return new FakeNode(text); }
  getElementById(id: string): FakeEl | null { return this.body.querySelector(`#${id}`); }
  addEventListener(): void {}
}

const searchMock = vi.fn();
const openFileMock = vi.fn();

vi.mock("../../src/core/companion-client.js", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../src/core/companion-client.js")>();
  return {
    ...actual,
    discover: async () => null,
    search: (...args: unknown[]) => searchMock(...args),
    openFile: (...args: unknown[]) => openFileMock(...args),
  };
});

const STORE_KEY = "fast-travel-local-search-prefs";

function resp(results: FileResult[], extra: Record<string, unknown> = {}) {
  return { results, total: results.length, page: 0, tookMs: 1, indexer: "Baloo", ...extra };
}

/** Let pending promise chains (storage reads, mocked fetches) settle. */
async function flush(): Promise<void> {
  for (let i = 0; i < 20; i++) await Promise.resolve();
  await new Promise((r) => setTimeout(r, 0));
  for (let i = 0; i < 20; i++) await Promise.resolve();
}

describe("results view (fake DOM)", () => {
  let doc: FakeDoc;
  let storage: ReturnType<typeof installMockStorage>;
  let mod: typeof import("../../src/newtab/local-search-results.js");

  const $ = (sel: string): FakeEl => {
    const el = doc.body.querySelector(sel);
    if (!el) throw new Error(`no element for ${sel}`);
    return el;
  };
  const storedPrefs = () => storage._backing[STORE_KEY] as LocalSearchPrefs;
  const pressKey = (key: string, extra: Record<string, unknown> = {}) =>
    $("#ls-input").fire("keydown", { key, ...extra });

  async function open(query: string, prefs: Partial<LocalSearchPrefs> = {}): Promise<void> {
    storage = installMockStorage({
      [STORE_KEY]: { ...PREFS_ENABLED, caseSensitive: false, exactPhrase: false, ...prefs },
    });
    await mod.openLocalSearch(query);
    await flush();
  }

  beforeEach(async () => {
    vi.resetModules();
    searchMock.mockReset();
    openFileMock.mockReset();
    openFileMock.mockResolvedValue({ ok: true });
    doc = new FakeDoc();
    const app = doc.createElement("div");
    app.id = "app";
    doc.body.appendChild(app);
    vi.stubGlobal("document", doc);
    mod = await import("../../src/newtab/local-search-results.js");
  });

  afterEach(async () => {
    // Let searches started by the last click settle while `document` still exists.
    await flush();
    mod.closeLocalSearch();
    await flush();
    vi.unstubAllGlobals();
  });

  it("an empty query shows the neutral prompt and never calls the companion", async () => {
    await open("");
    expect(searchMock).not.toHaveBeenCalled();
    expect($("#ls-status").className).toBe("ls-status ls-status-empty");
  });

  it("clearing the query after a search shows the neutral state, not an error", async () => {
    searchMock.mockResolvedValue(resp([makeFile("a")]));
    await open("a");
    expect(searchMock).toHaveBeenCalledTimes(1);

    const input = $("#ls-input");
    input.value = "   ";
    input.fire("input");
    await new Promise((r) => setTimeout(r, 300)); // past the 240 ms input debounce
    await flush();

    expect(searchMock).toHaveBeenCalledTimes(1);
    expect($("#ls-status").className).toBe("ls-status ls-status-empty");
    expect($("#ls-list").children.length).toBe(0);
    expect($("#ls-footer").className).toContain("hidden");
  });

  it("preselects the first row so Enter opens the top hit", async () => {
    searchMock.mockResolvedValue(resp([makeFile("a"), makeFile("b")]));
    await open("x");

    const rows = $("#ls-list").querySelectorAll(".ls-result-row");
    expect(rows.map((r) => r.classList.contains("active"))).toEqual([true, false]);
    expect(rows[0].getAttribute("aria-selected")).toBe("true");
    expect($("#ls-input").getAttribute("aria-activedescendant")).toBe(rows[0].id);
    expect($("#ls-input").getAttribute("aria-expanded")).toBe("true");

    pressKey("Enter");
    await flush();
    expect(openFileMock).toHaveBeenCalledWith(7333, "tok-abc", "/files/a.txt");
  });

  it("keeps the selection when 'Load more' appends rows", async () => {
    searchMock.mockResolvedValueOnce(resp([makeFile("a"), makeFile("b")], { total: 3 }));
    await open("x");
    pressKey("ArrowDown");
    expect($("#ls-footer").textContent).toBe("Showing 2 of 3 files");

    searchMock.mockResolvedValueOnce(resp([makeFile("c")], { total: 3, page: 1 }));
    $(".ls-load-more-btn").click();
    await flush();

    const rows = $("#ls-list").querySelectorAll(".ls-result-row");
    expect(rows.map((r) => r.classList.contains("active"))).toEqual([false, true, false]);
    expect($("#ls-footer").textContent).toBe("Showing all 3 files");
  });

  it("selects on mousemove, not mouseenter", async () => {
    searchMock.mockResolvedValue(resp([makeFile("a"), makeFile("b")]));
    await open("x");
    const rows = $("#ls-list").querySelectorAll(".ls-result-row");

    rows[1].fire("mouseenter"); // list scrolled under a parked pointer
    expect(rows[0].classList.contains("active")).toBe(true);

    rows[1].fire("mousemove");
    expect(rows.map((r) => r.classList.contains("active"))).toEqual([false, true]);
  });

  it("footer uses plain wording and keeps the indexer in the tooltip", async () => {
    searchMock.mockResolvedValue(resp([makeFile("a")], { total: 800, degraded: true }));
    await open("x");
    expect($("#ls-footer").textContent).toBe("Showing 1 of 800+ files");
    expect($("#ls-footer").title).toContain("Baloo");
    expect($("#ls-live").getAttribute("aria-live")).toBe("polite");
    expect($("#ls-live").textContent).toBe("Showing 1 of 800+ files");
  });

  it("renders the path left-to-right in a <bdi>, with titles, a folder dash and the contents tag", async () => {
    const folder: FileResult = { ...makeFile("src"), name: "src", path: "/home/u/src", dir: "/home/u", type: "folder", size: 0 };
    const hit: FileResult = { ...makeFile("notes"), matchedContent: true };
    searchMock.mockResolvedValue(resp([folder, hit]));
    await open("x");

    const rows = $("#ls-list").querySelectorAll(".ls-result-row");
    const bdi = rows[0].querySelector("bdi")!;
    expect(bdi.textContent).toBe("/home/u");
    expect(bdi.getAttribute("dir")).toBe("ltr");
    expect(rows[0].title).toBe("/home/u/src");
    expect(rows[0].querySelector(".ls-result-primary")!.title).toBe("src");
    expect(rows[0].querySelector(".ls-result-meta")!.textContent).toContain("—");
    expect(rows[0].querySelector(".ls-result-meta")!.textContent).not.toContain("0 B");
    expect(rows[0].querySelector(".ls-result-tag")).toBeNull();
    expect(rows[1].querySelector(".ls-result-tag")!.textContent).toBe("in contents");
    expect(rows[1].querySelector(".ls-reveal-btn")!.getAttribute("tabindex")).toBe("-1");
  });

  it("an empty result set with active filters says so and offers Clear filters", async () => {
    searchMock.mockResolvedValue(resp([]));
    await open("report", { filters: { types: ["image"] }, caseSensitive: true });

    expect($("#ls-status").textContent).toContain("with the current filters (Type: Image · Match case)");
    const btn = $(".ls-empty-clear-btn");
    expect(btn.textContent).toBe("Clear filters");

    btn.click();
    await flush();
    expect(storedPrefs().caseSensitive).toBe(false);
    expect(storedPrefs().filters.types).toBeUndefined();
    // Re-searched without the filters; no more "Clear filters" action.
    expect(searchMock).toHaveBeenCalledTimes(2);
    expect(doc.body.querySelector(".ls-empty-clear-btn")).toBeNull();
    expect($("#ls-status").textContent).toBe('No files match "report".');
  });

  it("the toolbar Clear filters button resets every filter and toggle", async () => {
    searchMock.mockResolvedValue(resp([makeFile("a")]));
    await open("a", {
      queryMode: "wildcard",
      exactPhrase: true,
      caseSensitive: true,
      filters: {
        types: ["image", "code"],
        titleOnly: true,
        content: true,
        pathPrefix: "/home",
        modifiedRange: { from: Date.now() - 86_400_000 },
      },
    });
    expect($("#ls-exact-phrase").checked).toBe(true);
    expect($("#ls-match-case").checked).toBe(true);

    const clear = $(".ls-clear-btn");
    expect(clear.textContent).toBe("Clear filters");
    clear.click();
    await flush();

    const p = storedPrefs();
    expect(p.exactPhrase).toBe(false);
    expect(p.caseSensitive).toBe(false);
    expect(Object.values(p.filters).filter((v) => v !== undefined)).toEqual([]);
    expect(p.queryMode).toBe("wildcard"); // not a filter — kept

    expect($("#ls-exact-phrase").checked).toBe(false);
    expect($("#ls-match-case").checked).toBe(false);
    expect($("#ls-title-only").checked).toBe(false);
    expect($("#ls-content-search").checked).toBe(false);
    expect($(".ls-path-input").value).toBe("");
    expect($(".ls-date-sel").value).toBe("any");
    expect(doc.body.querySelectorAll(".ls-type-chip").some((c) => c.classList.contains("active"))).toBe(false);
  });

  it("clicking a query-mode button moves the active state and aria-pressed", async () => {
    searchMock.mockResolvedValue(resp([makeFile("a")]));
    await open("a");
    const [simple, wildcard, regex] = doc.body.querySelectorAll(".ls-mode-btn");
    expect(simple.getAttribute("aria-pressed")).toBe("true");

    wildcard.click();
    expect([simple, wildcard, regex].map((b) => b.classList.contains("active"))).toEqual([false, true, false]);
    expect([simple, wildcard, regex].map((b) => b.getAttribute("aria-pressed"))).toEqual(["false", "true", "false"]);
  });

  it("locks the sort-direction button on Relevance and labels the direction", async () => {
    searchMock.mockResolvedValue(resp([makeFile("a")]));
    await open("a");
    const dir = $(".ls-sort-dir");
    expect(dir.disabled).toBe(true);

    const field = $(".ls-sort-field");
    field.value = "modified";
    field.fire("change");
    expect(dir.disabled).toBe(false);
    expect(dir.getAttribute("aria-label")).toContain("descending");
    dir.click();
    expect(dir.getAttribute("aria-label")).toContain("ascending (oldest first)");
  });

  it("a cleared token (after a 401) asks to re-pair instead of 'Cannot reach'", async () => {
    await open("x", { token: undefined });
    expect(searchMock).not.toHaveBeenCalled();
    expect($("#ls-status").textContent).toContain("paired again");
    expect($("#ls-status").textContent).not.toContain("Cannot reach");
  });
});
