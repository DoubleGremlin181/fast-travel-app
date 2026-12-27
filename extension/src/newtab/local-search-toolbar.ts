/**
 * Drive-style results toolbar for the local-search view.
 *
 * Pure, unit-tested exports:
 *   datePresetToRange — converts a named date preset to an epoch-ms range
 *   toggleType        — adds or removes a FileType string in the active set
 *
 * DOM export:
 *   mountToolbar — populates the #ls-toolbar element and returns a
 *                  ToolbarControls handle so the parent can sync it on open.
 */

import type { PingResponse, FileType } from "../core/companion-types.js";
import type { LocalSearchPrefs } from "../core/local-search-store.js";
import { setLocalSearchPrefs } from "../core/local-search-store.js";
import { regexAvailable, contentAvailable } from "../core/local-search-capabilities.js";

// ── Types ────────────────────────────────────────────────────────────────────

export type DatePreset = "any" | "week" | "month" | "year";

// ── Pure helpers (exported + unit-tested) ─────────────────────────────────────

/**
 * Convert a named date preset to an epoch-ms open-ended range, or undefined
 * for "any" (no filter). `now` must be an epoch-millisecond timestamp
 * (e.g. Date.now()).
 */
export function datePresetToRange(
  preset: DatePreset,
  now: number,
): { from: number } | undefined {
  if (preset === "any") return undefined;
  const DAY_MS = 86_400_000;
  if (preset === "week") return { from: now - 7 * DAY_MS };
  if (preset === "month") return { from: now - 30 * DAY_MS };
  return { from: now - 365 * DAY_MS }; // "year"
}

/**
 * Toggle a file-type string in the active types array.
 * If `type` is already present it is removed; otherwise it is appended.
 * Returns a new array — does not mutate the input.
 * An empty result means "all types" (no filter).
 */
export function toggleType(types: string[] | undefined, type: string): string[] {
  const current = types ?? [];
  if (current.includes(type)) {
    return current.filter((t) => t !== type);
  }
  return [...current, type];
}

// ── Internal helpers ─────────────────────────────────────────────────────────

/**
 * Infer which date preset a stored modifiedRange corresponds to.
 * Uses generous time windows (±1 week extra) to survive session gaps.
 * Returns "any" when no range is set or the age falls outside all bands.
 */
function inferDatePreset(
  modifiedRange: { from?: number; to?: number } | undefined,
  now: number,
): DatePreset {
  if (!modifiedRange?.from) return "any";
  const ageMs = now - modifiedRange.from;
  const DAY = 86_400_000;
  if (ageMs <= 8 * DAY) return "week";
  if (ageMs <= 35 * DAY) return "month";
  return "year";
}

// ── File-type chip definitions ───────────────────────────────────────────────

const FILE_TYPES: Array<{ value: FileType; label: string }> = [
  { value: "document", label: "Doc" },
  { value: "image", label: "Image" },
  { value: "video", label: "Video" },
  { value: "audio", label: "Audio" },
  { value: "archive", label: "Archive" },
  { value: "code", label: "Code" },
  { value: "folder", label: "Folder" },
  { value: "other", label: "Other" },
];

// ── Toolbar controls interface ───────────────────────────────────────────────

export interface ToolbarControls {
  /** Sync all control states to the given prefs + capability ping. */
  sync(prefs: LocalSearchPrefs, ping: PingResponse | null): void;
  /**
   * Reset every filter and toggle (same as the "Clear filters" button), then
   * re-run the search. Used by the empty-results "Clear filters" action.
   */
  clearFilters(): Promise<void>;
}

/**
 * The prefs patch that "Clear filters" writes: every filter AND every
 * matching toggle. Query mode, sort and view are not filters and are kept.
 */
export const CLEARED_FILTERS_PATCH = {
  exactPhrase: false,
  caseSensitive: false,
  filters: {
    types: undefined,
    titleOnly: undefined,
    content: undefined,
    pathPrefix: undefined,
    modifiedRange: undefined,
    createdRange: undefined,
  },
} as const;

/**
 * Human-readable labels for every filter/toggle that is currently narrowing
 * the result set. Empty array = nothing active. Used to explain an empty
 * result list ("No files match … with these filters: …").
 */
export function activeFilterLabels(
  prefs: Pick<LocalSearchPrefs, "filters" | "exactPhrase" | "caseSensitive" | "queryMode">,
  now: number = Date.now(),
): string[] {
  const out: string[] = [];
  const f = prefs.filters;
  if (f.types && f.types.length > 0) {
    const names = f.types.map(
      (t) => FILE_TYPES.find((d) => d.value === t)?.label ?? t,
    );
    out.push(`Type: ${names.join(", ")}`);
  }
  if (f.modifiedRange?.from || f.modifiedRange?.to) {
    const preset = inferDatePreset(f.modifiedRange, now);
    out.push(
      preset === "week" ? "Past week"
        : preset === "month" ? "Past month"
        : preset === "year" ? "Past year"
        : "Date modified",
    );
  }
  if (f.createdRange?.from || f.createdRange?.to) out.push("Date created");
  if (f.pathPrefix) out.push(`Path: ${f.pathPrefix}`);
  if (f.titleOnly) out.push("Title only");
  if (f.content) out.push("Contents");
  // Exact phrase is ignored by the companion in regex mode, so it is not narrowing anything there.
  if (prefs.exactPhrase && prefs.queryMode !== "regex") out.push("Exact phrase");
  if (prefs.caseSensitive) out.push("Match case");
  return out;
}

/** aria-label / tooltip text for the sort-direction button. */
export function sortDirLabel(field: string, dir: "asc" | "desc"): string {
  if (field === "relevance") return "Sort direction: best match first (fixed for Relevance)";
  return dir === "asc"
    ? "Sort direction: ascending (oldest first). Click to switch to descending"
    : "Sort direction: descending (newest first). Click to switch to ascending";
}

// View toggle icon markup
const ICON_LIST =
  '<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor"' +
  ' stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">' +
  '<line x1="8" y1="6" x2="21" y2="6"/>' +
  '<line x1="8" y1="12" x2="21" y2="12"/>' +
  '<line x1="8" y1="18" x2="21" y2="18"/>' +
  '<line x1="3" y1="6" x2="3.01" y2="6"/>' +
  '<line x1="3" y1="12" x2="3.01" y2="12"/>' +
  '<line x1="3" y1="18" x2="3.01" y2="18"/>' +
  "</svg>";

const ICON_GRID =
  '<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor"' +
  ' stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">' +
  '<rect x="3" y="3" width="7" height="7"/>' +
  '<rect x="14" y="3" width="7" height="7"/>' +
  '<rect x="14" y="14" width="7" height="7"/>' +
  '<rect x="3" y="14" width="7" height="7"/>' +
  "</svg>";

// ── DOM helper ───────────────────────────────────────────────────────────────

function mkEl<K extends keyof HTMLElementTagNameMap>(
  tag: K,
  attrs?: Record<string, string> | null,
  ...children: (string | Node)[]
): HTMLElementTagNameMap[K] {
  const e = document.createElement(tag);
  if (attrs) {
    for (const [k, v] of Object.entries(attrs)) {
      e.setAttribute(k, v);
    }
  }
  for (const c of children) {
    if (typeof c === "string") e.appendChild(document.createTextNode(c));
    else e.appendChild(c);
  }
  return e;
}

// ── Sort field definitions (exported for unit tests) ─────────────────────────

/**
 * Available sort fields in the toolbar dropdown.
 * "created" is intentionally absent — it was non-functional and has been
 * removed (Bug B). Any stored pref with field "created" is treated as
 * "relevance" in sync().
 */
export const SORT_FIELDS: Array<{
  value: "relevance" | "modified";
  label: string;
}> = [
  { value: "relevance", label: "Relevance" },
  { value: "modified", label: "Date modified" },
];

// ── Toolbar mount ─────────────────────────────────────────────────────────────

/**
 * Populate `container` (the #ls-toolbar element) with the Drive-style toolbar
 * controls. Returns a ToolbarControls handle to sync control state on open.
 *
 * @param container  The #ls-toolbar HTMLElement to populate.
 * @param onReSearch Callback to re-trigger the current search after prefs change.
 * @param onReRender Callback to re-render current results without a new search
 *                   (used for view-toggle: same data, different layout).
 */
export function mountToolbar(
  container: HTMLElement,
  onReSearch: () => void,
  onReRender?: () => void,
): ToolbarControls {
  // ── Closure state (kept in sync by the returned sync function) ─────────
  let _types: string[] = [];
  let _sortDir: "asc" | "desc" = "desc";
  let _view: "list" | "grid" = "list";
  let _queryMode: "simple" | "wildcard" | "regex" = "simple";

  // Forward-declared toggle elements (assigned in filterRow build below)
  let exactPhraseCheck: HTMLInputElement | null = null;
  let exactPhraseLabel: HTMLElement | null = null;

  /** Update the exact-phrase toggle's disabled state based on current _queryMode. */
  function syncExactPhraseEnabled(): void {
    if (!exactPhraseCheck || !exactPhraseLabel) return;
    const dis = _queryMode === "regex";
    exactPhraseCheck.disabled = dis;
    exactPhraseLabel.title = dis ? "Regex ignores phrase matching" : "";
    exactPhraseLabel.classList.toggle("ls-filter-toggle-disabled", dis);
  }

  /** Reflect _queryMode on all three mode buttons (class + aria-pressed). */
  function syncModeButtons(): void {
    for (const [mode, btn] of Object.entries(modeBtns)) {
      if (!btn) continue;
      const on = mode === _queryMode;
      btn.classList.toggle("active", on);
      btn.setAttribute("aria-pressed", String(on));
    }
  }

  /** Reflect sort field + direction on the direction button. */
  function syncSortDir(): void {
    const field = sortFieldSel.value;
    // Ascending relevance (worst match first) is meaningless — lock the button.
    sortDirBtn.disabled = field === "relevance";
    const label = sortDirLabel(field, _sortDir);
    sortDirBtn.title = label;
    sortDirBtn.setAttribute("aria-label", label);
    sortDirBtn.classList.toggle("asc", field !== "relevance" && _sortDir === "asc");
  }

  // ── Row 1: query-mode segmented control + sort ──────────────────────────

  const mainRow = mkEl("div", { class: "ls-toolbar-row ls-toolbar-main" });

  // -- Query-mode segmented control --

  const modeSeg = mkEl("div", {
    class: "ls-mode-seg",
    role: "group",
    "aria-label": "Query mode",
  });

  const MODE_DEFS: Array<{ value: "simple" | "wildcard" | "regex"; label: string }> = [
    { value: "simple", label: "Simple" },
    { value: "wildcard", label: "Wildcard" },
    { value: "regex", label: "Regex" },
  ];
  const modeBtns: Partial<Record<string, HTMLButtonElement>> = {};

  for (const { value, label } of MODE_DEFS) {
    const btn = mkEl("button", {
      type: "button",
      class: "ls-mode-btn",
      "data-mode": value,
      "aria-pressed": "false",
    }, label);
    if (value === "regex") {
      btn.disabled = true;
      btn.title = "Not supported by your indexer";
    }
    btn.addEventListener("click", () => {
      _queryMode = value;
      syncModeButtons();
      syncExactPhraseEnabled();
      void setLocalSearchPrefs({ queryMode: value }).then(onReSearch);
    });
    modeSeg.appendChild(btn);
    modeBtns[value] = btn;
  }
  mainRow.appendChild(modeSeg);

  // -- Sort: field dropdown + direction toggle --

  const sortWrap = mkEl("div", { class: "ls-sort" });

  const sortFieldSel = mkEl("select", {
    class: "ls-sort-field",
    "aria-label": "Sort by",
  }) as HTMLSelectElement;

  for (const { value, label } of SORT_FIELDS) {
    sortFieldSel.appendChild(mkEl("option", { value }, label));
  }
  sortFieldSel.addEventListener("change", () => {
    syncSortDir();
    void setLocalSearchPrefs({
      sort: { field: sortFieldSel.value as "relevance" | "modified" },
    }).then(onReSearch);
  });
  sortWrap.appendChild(sortFieldSel);

  // Direction toggle button (↓ desc / ↑ asc)
  const sortDirBtn = mkEl("button", {
    type: "button",
    class: "ls-sort-dir",
    "aria-label": sortDirLabel("relevance", "desc"),
    title: sortDirLabel("relevance", "desc"),
  }) as HTMLButtonElement;
  // Default sort field is relevance, where direction is fixed.
  sortDirBtn.disabled = true;
  // Down-arrow SVG
  sortDirBtn.innerHTML =
    '<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor"' +
    ' stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">' +
    '<path d="M12 5v14"/><path d="m19 12-7 7-7-7"/>' +
    "</svg>";
  sortDirBtn.addEventListener("click", () => {
    const next: "asc" | "desc" = _sortDir === "desc" ? "asc" : "desc";
    _sortDir = next;
    syncSortDir();
    void setLocalSearchPrefs({ sort: { dir: next } }).then(onReSearch);
  });
  sortWrap.appendChild(sortDirBtn);

  mainRow.appendChild(sortWrap);

  // -- View toggle (List / Grid) --

  const viewSeg = mkEl("div", {
    class: "ls-view-seg",
    role: "group",
    "aria-label": "View layout",
  });

  const listBtn = mkEl("button", {
    type: "button",
    class: "ls-view-btn active",
    "data-view": "list",
    "aria-pressed": "true",
    title: "List view",
    "aria-label": "List view",
  });
  listBtn.innerHTML = ICON_LIST;

  const gridBtn = mkEl("button", {
    type: "button",
    class: "ls-view-btn",
    "data-view": "grid",
    "aria-pressed": "false",
    title: "Grid view",
    "aria-label": "Grid view",
  });
  gridBtn.innerHTML = ICON_GRID;

  /** Reflect _view on both view buttons (class + aria-pressed). */
  function syncViewButtons(): void {
    listBtn.classList.toggle("active", _view === "list");
    listBtn.setAttribute("aria-pressed", String(_view === "list"));
    gridBtn.classList.toggle("active", _view === "grid");
    gridBtn.setAttribute("aria-pressed", String(_view === "grid"));
  }

  listBtn.addEventListener("click", () => {
    if (_view === "list") return;
    _view = "list";
    syncViewButtons();
    void setLocalSearchPrefs({ view: "list" }).then(() => {
      (onReRender ?? onReSearch)();
    });
  });

  gridBtn.addEventListener("click", () => {
    if (_view === "grid") return;
    _view = "grid";
    syncViewButtons();
    void setLocalSearchPrefs({ view: "grid" }).then(() => {
      (onReRender ?? onReSearch)();
    });
  });

  viewSeg.appendChild(listBtn);
  viewSeg.appendChild(gridBtn);
  mainRow.appendChild(viewSeg);

  container.appendChild(mainRow);

  // ── Row 2: type chips, date preset, path input, toggles, clear ─────────

  const filterRow = mkEl("div", { class: "ls-toolbar-row ls-filter-row" });

  // -- Type chips --

  const chipsWrap = mkEl("div", { class: "ls-type-chips" });
  const chipBtns: Partial<Record<FileType, HTMLButtonElement>> = {};

  /** Reflect _types on every chip (class + aria-pressed). */
  function syncChips(): void {
    for (const { value: v } of FILE_TYPES) {
      const on = _types.includes(v);
      chipBtns[v]?.classList.toggle("active", on);
      chipBtns[v]?.setAttribute("aria-pressed", String(on));
    }
  }

  for (const { value, label } of FILE_TYPES) {
    const chip = mkEl("button", {
      type: "button",
      class: "ls-type-chip",
      "data-type": value,
      "aria-pressed": "false",
      title: value.charAt(0).toUpperCase() + value.slice(1),
    }, label);
    chip.addEventListener("click", () => {
      const newTypes = toggleType(_types, value);
      _types = newTypes;
      // Optimistic UI update
      syncChips();
      void setLocalSearchPrefs({
        filters: { types: newTypes.length > 0 ? newTypes : undefined },
      }).then(onReSearch);
    });
    chipsWrap.appendChild(chip);
    chipBtns[value] = chip;
  }
  filterRow.appendChild(chipsWrap);

  // -- Date preset select --

  const dateSel = mkEl("select", {
    class: "ls-date-sel",
    "aria-label": "Date modified filter",
  }) as HTMLSelectElement;

  const DATE_OPTS: Array<{ value: DatePreset; label: string }> = [
    { value: "any", label: "Any time" },
    { value: "week", label: "Past week" },
    { value: "month", label: "Past month" },
    { value: "year", label: "Past year" },
  ];
  for (const { value, label } of DATE_OPTS) {
    dateSel.appendChild(mkEl("option", { value }, label));
  }
  dateSel.addEventListener("change", () => {
    const preset = dateSel.value as DatePreset;
    const range = datePresetToRange(preset, Date.now());
    void setLocalSearchPrefs({ filters: { modifiedRange: range } }).then(onReSearch);
  });
  filterRow.appendChild(dateSel);

  // -- Path prefix input (debounced 400 ms) --

  const pathInput = mkEl("input", {
    type: "text",
    class: "ls-path-input",
    placeholder: "Path…",
    "aria-label": "Filter by path prefix",
  }) as HTMLInputElement;

  let pathTimer: ReturnType<typeof setTimeout> | null = null;
  pathInput.addEventListener("input", () => {
    if (pathTimer !== null) {
      clearTimeout(pathTimer);
      pathTimer = null;
    }
    pathTimer = setTimeout(() => {
      pathTimer = null;
      const v = pathInput.value.trim();
      void setLocalSearchPrefs({ filters: { pathPrefix: v || undefined } }).then(onReSearch);
    }, 400);
  });
  filterRow.appendChild(pathInput);

  // -- Exact phrase toggle (disabled in Regex mode) --

  exactPhraseCheck = mkEl("input", {
    type: "checkbox",
    id: "ls-exact-phrase",
  }) as HTMLInputElement;
  exactPhraseCheck.addEventListener("change", () => {
    void setLocalSearchPrefs({ exactPhrase: (exactPhraseCheck as HTMLInputElement).checked })
      .then(onReSearch);
  });
  exactPhraseLabel = mkEl("label", {
    class: "ls-filter-toggle",
    for: "ls-exact-phrase",
  });
  exactPhraseLabel.appendChild(exactPhraseCheck);
  exactPhraseLabel.appendChild(document.createTextNode(" Exact phrase"));
  filterRow.appendChild(exactPhraseLabel);

  // -- Match case toggle --

  const matchCaseCheck = mkEl("input", {
    type: "checkbox",
    id: "ls-match-case",
  }) as HTMLInputElement;
  matchCaseCheck.addEventListener("change", () => {
    void setLocalSearchPrefs({ caseSensitive: matchCaseCheck.checked }).then(onReSearch);
  });
  const matchCaseLabel = mkEl("label", {
    class: "ls-filter-toggle",
    for: "ls-match-case",
  });
  matchCaseLabel.appendChild(matchCaseCheck);
  matchCaseLabel.appendChild(document.createTextNode(" Match case"));
  filterRow.appendChild(matchCaseLabel);

  // -- Title-only checkbox --

  const titleCheck = mkEl("input", {
    type: "checkbox",
    id: "ls-title-only",
  }) as HTMLInputElement;
  titleCheck.addEventListener("change", () => {
    void setLocalSearchPrefs({
      filters: { titleOnly: titleCheck.checked || undefined },
    }).then(onReSearch);
  });
  const titleLabel = mkEl("label", {
    class: "ls-filter-toggle",
    for: "ls-title-only",
  });
  titleLabel.appendChild(titleCheck);
  titleLabel.appendChild(document.createTextNode(" Title only"));
  filterRow.appendChild(titleLabel);

  // -- Content search checkbox (capability-gated; hidden until ping confirms) --

  const contentCheck = mkEl("input", {
    type: "checkbox",
    id: "ls-content-search",
  }) as HTMLInputElement;
  contentCheck.addEventListener("change", () => {
    void setLocalSearchPrefs({
      filters: { content: contentCheck.checked || undefined },
    }).then(onReSearch);
  });
  const contentLabel = mkEl("label", {
    class: "ls-filter-toggle ls-content-toggle hidden",
    for: "ls-content-search",
  });
  contentLabel.appendChild(contentCheck);
  contentLabel.appendChild(document.createTextNode(" Contents"));
  filterRow.appendChild(contentLabel);

  // -- Clear filters button --

  const clearBtn = mkEl(
    "button",
    {
      type: "button",
      class: "ls-clear-btn",
      title: "Reset type, date, path and all matching options",
    },
    "Clear filters",
  );

  async function clearFilters(): Promise<void> {
    // Drop a pending debounced path write so it cannot re-apply the old prefix.
    if (pathTimer !== null) {
      clearTimeout(pathTimer);
      pathTimer = null;
    }
    // Reset the UI immediately, then flush prefs and re-search.
    _types = [];
    syncChips();
    dateSel.value = "any";
    pathInput.value = "";
    titleCheck.checked = false;
    contentCheck.checked = false;
    matchCaseCheck.checked = false;
    if (exactPhraseCheck) exactPhraseCheck.checked = false;
    await setLocalSearchPrefs(CLEARED_FILTERS_PATCH);
    onReSearch();
  }

  clearBtn.addEventListener("click", () => void clearFilters());
  filterRow.appendChild(clearBtn);

  container.appendChild(filterRow);

  // ── sync function ─────────────────────────────────────────────────────────

  function sync(prefs: LocalSearchPrefs, ping: PingResponse | null): void {
    const now = Date.now();

    // Query mode
    _queryMode = prefs.queryMode;
    syncModeButtons();
    const regexBtn = modeBtns["regex"];
    if (regexBtn) {
      const ok = ping !== null && regexAvailable(ping);
      regexBtn.disabled = !ok;
      regexBtn.title = ok ? "" : "Not supported by your indexer";
    }

    // Sort field — treat legacy "created" value as "relevance" (Bug B fallback)
    const sortField = prefs.sort.field === "created" ? "relevance" : prefs.sort.field;
    sortFieldSel.value = sortField;

    // Sort direction
    _sortDir = prefs.sort.dir;
    syncSortDir();

    // Type chips
    _types = prefs.filters.types ?? [];
    syncChips();

    // Date preset
    dateSel.value = inferDatePreset(prefs.filters.modifiedRange, now);

    // Path prefix
    pathInput.value = prefs.filters.pathPrefix ?? "";

    // Exact phrase + match case toggles
    if (exactPhraseCheck) exactPhraseCheck.checked = prefs.exactPhrase;
    matchCaseCheck.checked = prefs.caseSensitive;
    syncExactPhraseEnabled();

    // Title only
    titleCheck.checked = prefs.filters.titleOnly === true;

    // Content toggle: visibility gated by capability, state from prefs
    const showContent = ping !== null && contentAvailable(ping);
    contentLabel.classList.toggle("hidden", !showContent);
    contentCheck.checked = prefs.filters.content === true;

    // View toggle
    _view = prefs.view;
    syncViewButtons();
  }

  return { sync, clearFilters };
}
