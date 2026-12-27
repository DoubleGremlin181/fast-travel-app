/**
 * Local-search results view + `s`-command intercept logic for the new-tab page.
 *
 * Pure, side-effect-free functions (shouldInterceptLocalSearch, buildSearchRequest,
 * navDown, navUp) live at the top and are unit-tested. All DOM work is deferred
 * behind initLocalSearch() / openLocalSearch() / closeLocalSearch() so module
 * import is safe in the Vitest / Node environment.
 */

import type { FastTravelConfig } from "../core/types.js";
import type { SearchRequest, Filters, FileResult, PingResponse } from "../core/companion-types.js";
import type { LocalSearchPrefs } from "../core/local-search-store.js";
import { getLocalSearchPrefs, setLocalSearchPrefs } from "../core/local-search-store.js";
import { buildTriggerMap } from "../core/parser.js";
import {
  discover,
  search as companionSearch,
  openFile as companionOpenFile,
  CompanionError,
} from "../core/companion-client.js";
import { renderFileTypeIcon } from "./file-type-icon.js";
import { showSnackbar } from "../ui/snackbar.js";
import { mountToolbar, activeFilterLabels } from "./local-search-toolbar.js";
import type { ToolbarControls } from "./local-search-toolbar.js";

// ── Pure functions (exported + unit-tested) ───────────────────────────────────

/**
 * Decide whether to intercept the newtab submit and open the local-search view.
 *
 * Returns `{ intercept: true, query }` only when ALL of:
 *   - prefs.enabled is true
 *   - prefs.token is set (paired)
 *   - the config does NOT define the `s` trigger (config command always wins)
 *   - input matches `^s(\s+.*)?$` (the `s` command, optionally followed by a query)
 *
 * Everything else returns `{ intercept: false }` — a strict no-op.
 */
export function shouldInterceptLocalSearch(
  input: string,
  prefs: LocalSearchPrefs,
  config: FastTravelConfig,
): { intercept: false } | { intercept: true; query: string } {
  if (!prefs.enabled || !prefs.token) return { intercept: false };
  if (buildTriggerMap(config).has("s")) return { intercept: false };
  const match = /^s(\s+(.*))?$/i.exec(input);
  if (!match) return { intercept: false };
  return { intercept: true, query: (match[2] ?? "").trim() };
}

/**
 * Build a SearchRequest from current prefs + query + recently-opened ids.
 * pageSize is always 50. page defaults to 0 (fresh search); pass a higher
 * value when fetching additional pages for "Load more".
 */
export function buildSearchRequest(
  prefs: LocalSearchPrefs,
  query: string,
  recentlyOpened: string[] = [],
  page: number = 0,
): SearchRequest {
  return {
    query,
    queryMode: prefs.queryMode,
    // Relevance is always best-match-first: the toolbar locks the direction
    // button for it, so a stored "asc" must not leak into the request.
    sort: prefs.sort.field === "relevance" ? { field: "relevance", dir: "desc" } : prefs.sort,
    filters: prefs.filters as Filters,
    page,
    pageSize: 50,
    ...(recentlyOpened.length > 0 ? { history: recentlyOpened } : {}),
    caseSensitive: prefs.caseSensitive,
    exactPhrase: prefs.exactPhrase,
  };
}

/**
 * Move selection down by one, clamping at the last item.
 * Returns -1 when total is 0 (nothing to select).
 */
export function navDown(index: number, total: number): number {
  if (total === 0) return -1;
  return Math.min(index + 1, total - 1);
}

/**
 * Move selection up by one, allowing deselection to -1 (above the list).
 * Returns -1 when total is 0.
 */
export function navUp(index: number, total: number): number {
  if (total === 0) return -1;
  return Math.max(index - 1, -1);
}

/**
 * Returns true when there are more results to load (loaded < total).
 * Used by the "Load more" button visibility logic and by unit tests.
 */
export function hasMore(loaded: number, total: number): boolean {
  return loaded < total;
}

/**
 * Return the next page number to fetch (current + 1).
 * Page numbering is 0-based; page 0 is always fetched by the initial search.
 */
export function nextPage(current: number): number {
  return current + 1;
}

/**
 * Pure append reducer: concatenate two result arrays.
 * Returns a new array without mutating either input.
 */
export function appendResults(prev: FileResult[], next: FileResult[]): FileResult[] {
  return [...prev, ...next];
}

/**
 * Pure reset reducer: returns an empty result array.
 * Semantically clears the accumulated result state for a new search.
 */
export function resetResults(): FileResult[] {
  return [];
}

/**
 * Plain-language footer text: how many results are shown out of how many.
 * `degraded` means the companion's total is a lower bound (capped or
 * best-effort index), shown as a trailing "+".
 */
export function footerText(loaded: number, total: number, degraded: boolean): string {
  const n = Math.max(total, loaded);
  const totalStr = `${n.toLocaleString()}${degraded ? "+" : ""}`;
  const noun = n === 1 && !degraded ? "file" : "files";
  if (loaded >= n && !degraded) {
    return n === 1 ? "Showing 1 file" : `Showing all ${totalStr} ${noun}`;
  }
  return `Showing ${loaded.toLocaleString()} of ${totalStr} ${noun}`;
}

/** Footer tooltip: which indexer answered, plus the lower-bound caveat. */
export function footerTitle(indexer: string, degraded: boolean): string {
  const by = indexer ? `Searched with ${indexer}` : "";
  const caveat = degraded
    ? "The index may be incomplete or the result list was capped, so the count is a lower bound"
    : "";
  return [by, caveat].filter(Boolean).join(". ");
}

/** Size column text. Folders have no meaningful size, so show a dash. */
export function sizeLabel(file: Pick<FileResult, "type" | "size">): string {
  if (file.type === "folder") return "—";
  return formatSize(file.size);
}

/** Message for an empty result set; names the active filters when there are any. */
export function emptyResultsMessage(query: string, filterLabels: string[]): string {
  const base = query ? `No files match "${query}"` : "No files found";
  if (filterLabels.length === 0) return `${base}.`;
  return `${base} with the current filters (${filterLabels.join(" · ")}).`;
}

/** True while the local-search results view is showing. */
export function isLocalSearchOpen(): boolean {
  return isOpen;
}

// ── DOM state (module-level; reset on closeLocalSearch) ───────────────────────

let isOpen = false;
let activeIndex = -1;
let currentResults: FileResult[] = [];
/** Monotonically-increasing generation counter prevents stale responses from
 * rendering after a newer search was started. */
let searchGeneration = 0;
let debounceTimer: ReturnType<typeof setTimeout> | null = null;

/** Last-known ping response; null until discover() resolves on open. */
let currentPing: PingResponse | null = null;

/** Toolbar controls handle, set in ensureContainer (lazy, once). */
let toolbarControls: ToolbarControls | null = null;

// ── Pagination state ──────────────────────────────────────────────────────────
/** Total result count from the last search response (may exceed loadedCount). */
let currentTotal = 0;
/** 0-based page index of the last fetched page. */
let currentPage = 0;
/** Query string used for the current search (needed by load-more). */
let currentQuery = "";
/** Indexer name from the last response, for the footer. */
let currentIndexer = "";
/** Degraded flag from the last response, for the footer. */
let currentDegraded = false;

// DOM refs — null until ensureContainer() runs
let lsContainer: HTMLElement | null = null;
let lsInput: HTMLInputElement | null = null;
let lsStatus: HTMLElement | null = null;
let lsList: HTMLElement | null = null;
let lsLoadMore: HTMLElement | null = null;
let lsFooter: HTMLElement | null = null;
/** Visually-hidden polite live region that announces the result count. */
let lsLive: HTMLElement | null = null;

/** DOM id for the result row at `index` (target of aria-activedescendant). */
function rowId(index: number): string {
  return `ls-row-${index}`;
}

/** IDs of the normal newtab hero elements to hide while the results view is open. */
const HERO_IDS = [
  "search-container",
  "chips-section",
  "typo-container",
  "onboarding-hint",
] as const;

// ── Initialization (called once from newtab.ts after DOM is ready) ────────────

/**
 * Register the document-level Escape handler. Call once from newtab.ts.
 * Kept out of module-level scope so the module is safe to import in Node/tests.
 */
export function initLocalSearch(): void {
  document.addEventListener("keydown", (e: KeyboardEvent) => {
    if (!isOpen) return;
    if (e.key === "Escape") closeLocalSearch();
  });
}

// ── DOM creation (lazy — first call to openLocalSearch) ───────────────────────

function ensureContainer(): void {
  if (lsContainer) return;
  const app = document.getElementById("app");
  if (!app) return;

  lsContainer = document.createElement("div");
  lsContainer.id = "ls-container";
  lsContainer.className = "hidden";
  lsContainer.setAttribute("role", "region");
  lsContainer.setAttribute("aria-label", "Local file search");

  // ── Header: back button + compact search input ──────────────────────────
  const header = document.createElement("div");
  header.id = "ls-header";

  const backBtn = document.createElement("button");
  backBtn.id = "ls-back";
  backBtn.type = "button";
  backBtn.setAttribute("aria-label", "Back to Fast Travel");
  backBtn.innerHTML =
    '<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">' +
    '<path d="M19 12H5"/><path d="m12 19-7-7 7-7"/></svg>';
  backBtn.addEventListener("click", closeLocalSearch);
  header.appendChild(backBtn);

  const inputWrapper = document.createElement("div");
  inputWrapper.id = "ls-input-wrapper";
  lsInput = document.createElement("input");
  lsInput.id = "ls-input";
  lsInput.type = "text";
  lsInput.autocomplete = "off";
  lsInput.spellcheck = false;
  lsInput.setAttribute("aria-label", "Search local files");
  lsInput.placeholder = "Search files…";
  // Combobox pattern: focus stays in the input, arrows move the active option.
  lsInput.setAttribute("role", "combobox");
  lsInput.setAttribute("aria-autocomplete", "list");
  lsInput.setAttribute("aria-controls", "ls-list");
  lsInput.setAttribute("aria-expanded", "false");
  inputWrapper.appendChild(lsInput);
  header.appendChild(inputWrapper);

  lsContainer.appendChild(header);

  // ── Toolbar: Drive-style query-mode, sort, filter controls + view toggle ─
  const toolbar = document.createElement("div");
  toolbar.id = "ls-toolbar";
  lsContainer.appendChild(toolbar);
  toolbarControls = mountToolbar(
    toolbar,
    () => { if (lsInput) void runSearch(lsInput.value); },
    rerenderCurrentResults,
  );

  // ── Status area: loading / empty / error / disconnected ─────────────────
  lsStatus = document.createElement("div");
  lsStatus.id = "ls-status";
  lsStatus.className = "ls-status hidden";
  lsStatus.setAttribute("role", "status");
  lsStatus.setAttribute("aria-live", "polite");
  lsContainer.appendChild(lsStatus);

  // ── Results list ─────────────────────────────────────────────────────────
  lsList = document.createElement("div");
  lsList.id = "ls-list";
  lsList.setAttribute("role", "listbox");
  lsList.setAttribute("aria-label", "File search results");
  lsList.dataset.view = "list"; // updated to "grid" on view-toggle
  lsContainer.appendChild(lsList);

  // ── Load more affordance ─────────────────────────────────────────────────
  lsLoadMore = document.createElement("div");
  lsLoadMore.id = "ls-load-more";
  lsLoadMore.className = "ls-load-more hidden";
  const loadMoreBtn = document.createElement("button");
  loadMoreBtn.type = "button";
  loadMoreBtn.className = "ls-load-more-btn";
  loadMoreBtn.textContent = "Load more";
  loadMoreBtn.addEventListener("click", () => void loadMoreResults());
  lsLoadMore.appendChild(loadMoreBtn);
  lsContainer.appendChild(lsLoadMore);

  // ── Footer: total + indexer + degraded note ──────────────────────────────
  lsFooter = document.createElement("div");
  lsFooter.id = "ls-footer";
  lsFooter.className = "ls-footer hidden";
  lsContainer.appendChild(lsFooter);

  // Always-rendered live region: a region that toggles display:none is not
  // announced reliably, so the count is mirrored here for screen readers.
  lsLive = document.createElement("div");
  lsLive.id = "ls-live";
  lsLive.className = "ls-sr-only";
  lsLive.setAttribute("aria-live", "polite");
  lsLive.setAttribute("aria-atomic", "true");
  lsContainer.appendChild(lsLive);

  app.appendChild(lsContainer);

  // Wire keyboard navigation on the local search input
  lsInput.addEventListener("keydown", handleInputKeydown);
  lsInput.addEventListener("input", handleInputChange);
}

// ── Keyboard handling ─────────────────────────────────────────────────────────

function handleInputKeydown(e: KeyboardEvent): void {
  if (e.key === "ArrowDown") {
    e.preventDefault();
    activeIndex = navDown(activeIndex, currentResults.length);
    updateActiveRow();
    scrollActiveRowIntoView();
  } else if (e.key === "ArrowUp") {
    e.preventDefault();
    activeIndex = navUp(activeIndex, currentResults.length);
    updateActiveRow();
    scrollActiveRowIntoView();
  } else if (e.key === "Enter" && activeIndex >= 0) {
    e.preventDefault();
    if (e.shiftKey) {
      void doReveal(activeIndex);
    } else {
      void doOpen(activeIndex);
    }
  } else if (e.key === "Escape") {
    closeLocalSearch();
  }
}

function handleInputChange(): void {
  if (!lsInput) return;
  const query = lsInput.value;
  if (debounceTimer !== null) {
    clearTimeout(debounceTimer);
    debounceTimer = null;
  }
  debounceTimer = setTimeout(() => {
    debounceTimer = null;
    void runSearch(query);
  }, 240);
}

// ── Open / close ──────────────────────────────────────────────────────────────

/**
 * Take over the new-tab view: hide the hero, show the results container, and
 * run an initial search for `query`. Exported so newtab.ts can call it.
 */
export async function openLocalSearch(query: string): Promise<void> {
  ensureContainer();
  if (!lsContainer || !lsInput) return;

  isOpen = true;
  activeIndex = -1;
  currentResults = [];

  // Hide normal newtab elements
  for (const id of HERO_IDS) {
    document.getElementById(id)?.classList.add("ls-hidden");
  }

  lsContainer.classList.remove("hidden");
  lsInput.value = query;
  lsInput.focus();
  lsInput.select();

  // Sync toolbar to current prefs (reflects persisted selections on open).
  // currentPing may be null on first open — toolbar shows safe defaults.
  const prefs = await getLocalSearchPrefs();
  if (!isOpen) return;
  // Apply persisted view layout immediately so the first render uses the right layout.
  if (lsList) lsList.dataset.view = prefs.view;
  toolbarControls?.sync(prefs, currentPing);

  // Fire discover in the background; update capability gating when it resolves.
  void discover().then((result) => {
    if (!isOpen) return;
    currentPing = result?.ping ?? null;
    void getLocalSearchPrefs().then((p) => {
      if (isOpen) toolbarControls?.sync(p, currentPing);
    });
  });

  if (query) {
    await runSearch(query);
  } else {
    showEmptyQueryState();
  }
}

/**
 * Restore the normal launcher view. Called on Escape, back button, or from
 * newtab.ts.
 */
export function closeLocalSearch(): void {
  if (!isOpen) return;
  isOpen = false;
  currentPing = null;
  searchGeneration++;

  if (debounceTimer !== null) {
    clearTimeout(debounceTimer);
    debounceTimer = null;
  }

  lsContainer?.classList.add("hidden");
  clearStatusAndList();

  currentResults = [];
  activeIndex = -1;
  currentTotal = 0;
  currentPage = 0;
  currentQuery = "";
  currentIndexer = "";
  currentDegraded = false;

  // Restore normal newtab elements
  for (const id of HERO_IDS) {
    document.getElementById(id)?.classList.remove("ls-hidden");
  }

  // Return focus to the main search bar
  (document.getElementById("search-input") as HTMLInputElement | null)?.focus();
}

// ── Search ────────────────────────────────────────────────────────────────────

async function runSearch(query: string): Promise<void> {
  const gen = ++searchGeneration;
  // Reset pagination state for a fresh search
  currentPage = 0;
  currentQuery = query;

  // An empty / whitespace-only query is not an error: show the neutral prompt
  // and never ask the companion (it rejects it with "query: empty input").
  if (!query.trim()) {
    currentTotal = 0;
    showEmptyQueryState();
    return;
  }

  showLoading();

  const prefs = await getLocalSearchPrefs();
  if (gen !== searchGeneration || !isOpen) return;

  if (!showNotReady(prefs)) return;

  const req = buildSearchRequest(prefs, query, prefs.recentlyOpened ?? []);

  try {
    const resp = await companionSearch(prefs.port!, prefs.token!, req);
    if (gen !== searchGeneration || !isOpen) return;
    renderResults(
      resp.results, resp.total, resp.indexer, resp.degraded ?? false, query, false,
      activeFilterLabels(prefs),
    );
  } catch (err) {
    if (gen !== searchGeneration || !isOpen) return;
    if (err instanceof CompanionError && err.code === "unauthorized") {
      // The stored token is kept: "unauthorized" also covers something else
      // answering on the companion's port, which must not unpair the user. The
      // settings screen decides pairing state by verifying the companion.
      showUnauthorized();
    } else if (err instanceof CompanionError && err.code === "network") {
      showDisconnected();
    } else {
      showError(err instanceof Error ? err.message : String(err), query);
    }
  }
}

/**
 * Guard for anything that needs the companion. Returns true when prefs hold
 * both a token and a port. Otherwise renders the right explanation and
 * returns false: a missing token means pairing was lost (e.g. cleared after a
 * 401) and the user must re-pair; only a missing port is "cannot reach".
 */
function showNotReady(prefs: LocalSearchPrefs): boolean {
  if (!prefs.token) {
    showUnauthorized();
    return false;
  }
  if (!prefs.port) {
    showDisconnected();
    return false;
  }
  return true;
}

/** Drop rows + everything derived from them (footer, load-more, ARIA state). */
function clearList(): void {
  // No rows on screen means nothing may be opened by Enter either.
  currentResults = [];
  activeIndex = -1;
  lsList?.replaceChildren();
  if (lsLoadMore) lsLoadMore.className = "ls-load-more hidden";
  if (lsFooter) lsFooter.className = "ls-footer hidden";
  if (lsLive) lsLive.textContent = "";
  lsInput?.setAttribute("aria-expanded", "false");
  lsInput?.removeAttribute("aria-activedescendant");
}

// ── State renderers ───────────────────────────────────────────────────────────

function clearStatusAndList(): void {
  if (lsStatus) {
    lsStatus.className = "ls-status hidden";
    lsStatus.replaceChildren();
  }
  clearList();
}

function showLoading(): void {
  if (!lsStatus || !lsList || !lsFooter) return;
  clearList();
  lsStatus.className = "ls-status ls-status-loading";
  lsStatus.replaceChildren();
  const spinner = document.createElement("div");
  spinner.className = "ls-spinner";
  spinner.setAttribute("aria-hidden", "true");
  lsStatus.appendChild(spinner);
  const label = document.createElement("span");
  label.textContent = "Searching…";
  lsStatus.appendChild(label);
}

function showEmptyQueryState(): void {
  if (!lsStatus || !lsList || !lsFooter) return;
  clearList();
  lsStatus.className = "ls-status ls-status-empty";
  lsStatus.textContent = "Type a query to search your local files.";
}

function showDisconnected(): void {
  if (!lsStatus || !lsList || !lsFooter) return;
  clearList();
  lsStatus.className = "ls-status ls-status-disconnected";
  lsStatus.replaceChildren();
  const msg = document.createElement("p");
  msg.textContent = "Cannot reach the Fast Travel companion.";
  lsStatus.appendChild(msg);
  lsStatus.appendChild(makeSettingsLink("Check Local Search settings →"));
}

function showUnauthorized(): void {
  if (!lsStatus || !lsList || !lsFooter) return;
  clearList();
  lsStatus.className = "ls-status ls-status-disconnected";
  lsStatus.replaceChildren();
  const msg = document.createElement("p");
  msg.textContent = "The companion needs to be paired again.";
  lsStatus.appendChild(msg);
  lsStatus.appendChild(makeSettingsLink("Re-pair in Local Search settings →"));
}

function showError(message: string, query: string): void {
  if (!lsStatus || !lsList || !lsFooter) return;
  clearList();
  lsStatus.className = "ls-status ls-status-error";
  lsStatus.replaceChildren();
  // Bug A: show a friendly heading plus the companion's exact error message
  const heading = document.createElement("p");
  heading.className = "ls-status-heading";
  heading.textContent = "Couldn't run that search";
  lsStatus.appendChild(heading);
  const detail = document.createElement("p");
  detail.className = "ls-status-detail";
  detail.textContent = message;
  lsStatus.appendChild(detail);
  const retryBtn = document.createElement("button");
  retryBtn.type = "button";
  retryBtn.className = "ls-retry-btn";
  retryBtn.textContent = "Retry";
  retryBtn.addEventListener("click", () => void runSearch(query));
  lsStatus.appendChild(retryBtn);
}

function makeSettingsLink(text: string): HTMLParagraphElement {
  const hint = document.createElement("p");
  hint.className = "ls-status-hint";
  const a = document.createElement("a");
  a.href = "../options/options.html#/local-search";
  a.target = "_blank";
  a.rel = "noopener";
  a.textContent = text;
  hint.appendChild(a);
  return hint;
}

// ── Results rendering ─────────────────────────────────────────────────────────

/**
 * Render (or append) search results into the list.
 *
 * When `append` is false (fresh search): clears the list, resets
 * currentResults, and rebuilds all rows from scratch.
 *
 * When `append` is true (load-more): concatenates onto currentResults and
 * appends only the new rows to the existing DOM — keeps keyboard nav index
 * across appended items because updateActiveRow() queries the full DOM.
 */
function renderResults(
  results: FileResult[],
  total: number,
  indexer: string,
  degraded: boolean,
  query: string,
  append: boolean,
  filterLabels: string[] = [],
): void {
  if (!lsStatus || !lsList || !lsFooter) return;

  if (!append) {
    // Fresh search: reset accumulated state. Preselect the top hit so Enter
    // opens it without an ArrowDown first.
    currentResults = results;
    activeIndex = results.length > 0 ? 0 : -1;
    currentTotal = total;
    currentIndexer = indexer;
    currentDegraded = degraded;

    if (results.length === 0) {
      clearList();
      lsStatus.className = "ls-status ls-status-empty";
      lsStatus.replaceChildren();
      const msg = document.createElement("p");
      msg.textContent = emptyResultsMessage(query, filterLabels);
      lsStatus.appendChild(msg);
      if (filterLabels.length > 0) {
        // Sticky filters are the usual reason for an unexpected empty list.
        const clearBtn = document.createElement("button");
        clearBtn.type = "button";
        clearBtn.className = "ls-retry-btn ls-empty-clear-btn";
        clearBtn.textContent = "Clear filters";
        clearBtn.addEventListener("click", () => {
          void toolbarControls?.clearFilters();
          lsInput?.focus();
        });
        lsStatus.appendChild(clearBtn);
      }
      return;
    }

    lsStatus.className = "ls-status hidden";
    lsStatus.replaceChildren();

    lsList.replaceChildren();
    results.forEach((file, i) => {
      lsList!.appendChild(buildResultRow(file, i));
    });
    updateActiveRow();
  } else {
    // Load-more: append to existing state
    const startIndex = currentResults.length;
    currentResults = appendResults(currentResults, results);
    currentTotal = total;
    currentIndexer = indexer;
    currentDegraded = degraded;

    results.forEach((file, i) => {
      lsList!.appendChild(buildResultRow(file, startIndex + i));
    });

    // activeIndex is untouched, so the selection stays on the same row.
    updateActiveRow();
  }

  // Show/hide load-more button
  if (lsLoadMore) {
    lsLoadMore.className = hasMore(currentResults.length, currentTotal)
      ? "ls-load-more"
      : "ls-load-more hidden";
    const btn = lsLoadMore.querySelector<HTMLButtonElement>(".ls-load-more-btn");
    if (btn) {
      btn.textContent = "Load more";
      btn.disabled = false;
    }
  }

  lsInput?.setAttribute("aria-expanded", "true");

  // Footer: "Showing X of Y files"; indexer name lives in the tooltip.
  updateFooter(currentResults.length, currentTotal, currentIndexer, currentDegraded);
}

function updateFooter(loaded: number, total: number, indexer: string, degraded: boolean): void {
  if (!lsFooter) return;
  lsFooter.className = "ls-footer";
  lsFooter.replaceChildren();
  const text = footerText(loaded, total, degraded);
  lsFooter.title = footerTitle(indexer, degraded);
  const countEl = document.createElement("span");
  countEl.className = "ls-footer-count";
  countEl.textContent = text;
  lsFooter.appendChild(countEl);
  // Announce the count (polite) — sighted users read it in the footer.
  if (lsLive) lsLive.textContent = text;
}

/**
 * Re-render the currently loaded results in the current view layout,
 * WITHOUT issuing a new network request.
 *
 * Called by the view toggle so switching list ⇄ grid is instant.
 * Reads prefs.view from storage to pick up the just-written value.
 */
function rerenderCurrentResults(): void {
  if (!lsList || currentResults.length === 0) return;

  void getLocalSearchPrefs().then((prefs) => {
    if (!lsList || !isOpen) return;
    lsList.dataset.view = prefs.view;
    lsList.replaceChildren();
    currentResults.forEach((file, i) => {
      lsList!.appendChild(buildResultRow(file, i));
    });
    // Restore active highlight
    updateActiveRow();
    // Keep load-more state consistent
    if (lsLoadMore) {
      lsLoadMore.className = hasMore(currentResults.length, currentTotal)
        ? "ls-load-more"
        : "ls-load-more hidden";
    }
  });
}

/**
 * Fetch the next page of results (same query/prefs, incremented page number)
 * and APPEND them to the current list.  Reuses the current searchGeneration so
 * a concurrent new search will silently discard this response.
 */
async function loadMoreResults(): Promise<void> {
  const gen = searchGeneration; // snapshot — don't increment
  const page = nextPage(currentPage);

  // Show loading state on the button
  if (lsLoadMore) {
    const btn = lsLoadMore.querySelector<HTMLButtonElement>(".ls-load-more-btn");
    if (btn) {
      btn.textContent = "Loading…";
      btn.disabled = true;
    }
  }

  const prefs = await getLocalSearchPrefs();
  if (gen !== searchGeneration || !isOpen) return;

  if (!showNotReady(prefs)) return;

  const req = buildSearchRequest(prefs, currentQuery, prefs.recentlyOpened ?? [], page);

  try {
    const resp = await companionSearch(prefs.port!, prefs.token!, req);
    if (gen !== searchGeneration || !isOpen) return;
    currentPage = page;
    renderResults(resp.results, resp.total, resp.indexer, resp.degraded ?? false, currentQuery, true);
  } catch (err) {
    if (gen !== searchGeneration || !isOpen) return;
    // Reset button so the user can retry
    if (lsLoadMore) {
      const btn = lsLoadMore.querySelector<HTMLButtonElement>(".ls-load-more-btn");
      if (btn) {
        btn.textContent = "Load more";
        btn.disabled = false;
      }
    }
    if (err instanceof CompanionError && err.code === "unauthorized") {
      showUnauthorized();
    } else if (err instanceof CompanionError && err.code === "network") {
      showDisconnected();
    } else {
      showSnackbar({
        message: `Load more failed: ${err instanceof Error ? err.message : String(err)}`,
      });
    }
  }
}

function buildResultRow(file: FileResult, index: number): HTMLElement {
  const row = document.createElement("div");
  row.className = "ls-result-row";
  row.setAttribute("role", "option");
  row.setAttribute("aria-selected", "false");
  row.id = rowId(index);
  row.dataset.index = String(index);
  // Full path as tooltip: recovers truncated text, and the only place the
  // location shows in grid view.
  row.title = file.path;

  // Per-type icon: tinted SVG, used in both list and grid views.
  // Size is controlled by CSS (.ls-result-icon width/height) — the SVG
  // inside scales to 60% of the container via .ls-type-icon-svg.
  const iconEl = document.createElement("div");
  iconEl.className = "ls-result-icon";
  renderFileTypeIcon(iconEl, file.type, file.ext);
  row.appendChild(iconEl);

  // Primary name + secondary path
  const textBlock = document.createElement("div");
  textBlock.className = "ls-result-text";

  const primary = document.createElement("span");
  primary.className = "ls-result-primary";
  primary.textContent = file.name;
  primary.title = file.name;
  textBlock.appendChild(primary);

  const secondary = document.createElement("span");
  secondary.className = "ls-result-secondary";
  // .ls-result-path truncates on the left (direction: rtl) so the tail of the
  // path stays visible; the <bdi dir="ltr"> keeps the path itself rendering
  // left-to-right, so the leading "/" is not moved to the end.
  const pathEl = document.createElement("span");
  pathEl.className = "ls-result-path";
  const bdi = document.createElement("bdi");
  bdi.setAttribute("dir", "ltr");
  bdi.textContent = file.dir;
  pathEl.appendChild(bdi);
  secondary.appendChild(pathEl);
  if (file.matchedContent) {
    // Say why a file whose name doesn't match is in the list.
    const tag = document.createElement("span");
    tag.className = "ls-result-tag";
    tag.textContent = "in contents";
    secondary.appendChild(tag);
  }
  textBlock.appendChild(secondary);

  row.appendChild(textBlock);

  // Compact meta: date + size
  const meta = document.createElement("div");
  meta.className = "ls-result-meta";
  const dateEl = document.createElement("span");
  dateEl.textContent = formatDate(file.modifiedAt);
  if (file.modifiedAt !== 0) {
    dateEl.title = `Modified ${new Date(file.modifiedAt).toLocaleString()}`;
  }
  meta.appendChild(dateEl);
  const sizeEl = document.createElement("span");
  sizeEl.textContent = sizeLabel(file);
  meta.appendChild(sizeEl);
  row.appendChild(meta);

  // Reveal-in-file-manager button (Shift+Enter affordance)
  const revealBtn = document.createElement("button");
  revealBtn.type = "button";
  revealBtn.className = "ls-reveal-btn";
  // Not a tab stop: it is invisible until hover/active and sits inside an
  // option. Keyboard users reveal with Shift+Enter on the active row.
  revealBtn.tabIndex = -1;
  revealBtn.setAttribute("tabindex", "-1");
  revealBtn.title = "Reveal in file manager (Shift+Enter)";
  revealBtn.setAttribute("aria-label", `Reveal ${file.name} in file manager`);
  // Folder / reveal icon
  revealBtn.innerHTML =
    '<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor"' +
    ' stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">' +
    '<path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z"/>' +
    "</svg>";
  revealBtn.addEventListener("click", (e) => {
    e.stopPropagation();
    void doReveal(index);
  });
  row.appendChild(revealBtn);

  // Mouse: real pointer movement selects, click opens. Deliberately NOT
  // mouseenter — that also fires when the list scrolls under a parked pointer
  // and would steal the keyboard selection.
  row.addEventListener("mousemove", () => {
    if (activeIndex === index) return;
    activeIndex = index;
    updateActiveRow();
  });
  row.addEventListener("click", () => void doOpen(index));

  return row;
}

function updateActiveRow(): void {
  if (!lsList) return;
  lsList.querySelectorAll<HTMLElement>(".ls-result-row").forEach((row, i) => {
    const active = i === activeIndex;
    row.classList.toggle("active", active);
    row.setAttribute("aria-selected", String(active));
  });
  if (!lsInput) return;
  if (activeIndex >= 0 && activeIndex < currentResults.length) {
    lsInput.setAttribute("aria-activedescendant", rowId(activeIndex));
  } else {
    lsInput.removeAttribute("aria-activedescendant");
  }
}

function scrollActiveRowIntoView(): void {
  if (!lsList || activeIndex < 0) return;
  const rows = lsList.querySelectorAll<HTMLElement>(".ls-result-row");
  rows[activeIndex]?.scrollIntoView({ block: "nearest" });
}

// ── File actions ──────────────────────────────────────────────────────────────

async function doOpen(index: number): Promise<void> {
  const file = currentResults[index];
  if (!file) return;
  const prefs = await getLocalSearchPrefs();
  if (!showNotReady(prefs)) return;
  try {
    await companionOpenFile(prefs.port!, prefs.token!, file.path);
    await recordRecentlyOpened(file.id);
  } catch (err) {
    await handleFileActionError(err);
  }
}

async function doReveal(index: number): Promise<void> {
  const file = currentResults[index];
  if (!file) return;
  const prefs = await getLocalSearchPrefs();
  if (!showNotReady(prefs)) return;
  try {
    await companionOpenFile(prefs.port!, prefs.token!, file.path, true);
    await recordRecentlyOpened(file.id);
  } catch (err) {
    await handleFileActionError(err);
  }
}

async function handleFileActionError(err: unknown): Promise<void> {
  if (err instanceof CompanionError && err.code === "unauthorized") {
    showUnauthorized();
  } else {
    showSnackbar({
      message: `Could not open file: ${err instanceof Error ? err.message : String(err)}`,
    });
  }
}

/** Prepend `id` to recentlyOpened, dedupe, and cap at 30. */
async function recordRecentlyOpened(id: string): Promise<void> {
  const prefs = await getLocalSearchPrefs();
  const existing = prefs.recentlyOpened ?? [];
  const next = [id, ...existing.filter((x) => x !== id)].slice(0, 30);
  await setLocalSearchPrefs({ recentlyOpened: next });
}

// ── Formatting helpers ────────────────────────────────────────────────────────

export function formatSize(bytes: number): string {
  if (bytes < 1_024) return `${bytes} B`;
  if (bytes < 1_048_576) return `${(bytes / 1_024).toFixed(1)} KB`;
  if (bytes < 1_073_741_824) return `${(bytes / 1_048_576).toFixed(1)} MB`;
  return `${(bytes / 1_073_741_824).toFixed(1)} GB`;
}

/**
 * Format an epoch-milliseconds timestamp as a human-readable relative time.
 * Falls back to locale date string for dates older than a week.
 * Returns "—" when ts is 0 (unknown timestamp per protocol spec).
 */
export function formatDate(ts: number): string {
  if (ts === 0) return "—";
  const date = new Date(ts);
  const diffMin = Math.floor((Date.now() - date.getTime()) / 60_000);
  if (diffMin < 1) return "just now";
  if (diffMin < 60) return `${diffMin}m ago`;
  const diffHr = Math.floor(diffMin / 60);
  if (diffHr < 24) return `${diffHr}h ago`;
  const diffDay = Math.floor(diffHr / 24);
  if (diffDay < 7) return `${diffDay}d ago`;
  return date.toLocaleDateString();
}
