/**
 * Local Search settings screen — companion status, install guide, pairing by
 * code, enable toggle, ‘s’-keyword collision guard, capability-gated defaults.
 *
 * Pairing: the companion shows a one-time code on its own setup page (which
 * only the companion can open); the user types it here. Nothing on this
 * screen can open a pairing window by itself.
 */

import { el, card, screenHeader } from "../dom.js";
import { getConfig } from "../data.js";
import { showSnackbar } from "../../ui/snackbar.js";
import * as companionClient from "../../core/companion-client.js";
import { getLocalSearchPrefs, setLocalSearchPrefs } from "../../core/local-search-store.js";
import { buildTriggerMap } from "../../core/parser.js";
import type { FastTravelConfig } from "../../core/types.js";
import type { PingResponse } from "../../core/companion-types.js";
import type { DiscoverResult } from "../../core/companion-client.js";
import { newestCompanionVersion, isCompanionOutdated } from "../../core/companion-update.js";
import {
  regexAvailable,
  contentAvailable,
} from "../../core/local-search-capabilities.js";

// Re-export so the existing test surface (tests/unit/local-search-screen.test.ts)
// continues to import from this module without changes.
export { regexAvailable, contentAvailable };

// ── Status type ────────────────────────────────────────────────────────────────

export type CompanionStatus =
  | "notFound"
  | "unpaired"
  | "connected"
  | "disconnected"
  | "companionTooOld"
  | "extensionTooOld";

// ── Pure helpers (exported for unit tests) ────────────────────────────────────

/**
 * Detect the host OS from a User-Agent string.
 * Returns "windows", "macos", or "linux" (default).
 */
export function detectOS(ua: string): "windows" | "macos" | "linux" {
  const lower = ua.toLowerCase();
  if (lower.includes("win")) return "windows";
  if (lower.includes("mac")) return "macos";
  return "linux";
}

/**
 * Returns true if the config already maps the trigger "s" to a command.
 * The check is case-insensitive because buildTriggerMap lower-cases all
 * triggers before inserting them.
 */
export function configHasSTrigger(config: FastTravelConfig): boolean {
  return buildTriggerMap(config).has("s");
}

/**
 * Derive the companion connection status from a discover() result and stored
 * prefs.
 *
 * - null + never paired          → "notFound"
 * - null + paired before         → "disconnected"  (companion went away)
 * - protocol version mismatch    → "companionTooOld" / "extensionTooOld"
 * - companion proved our token   → "connected"
 * - otherwise                    → "unpaired"
 */
export function deriveStatus(
  result: Pick<DiscoverResult, "verified" | "compat"> | null,
  prefs: { port?: number; token?: string },
): CompanionStatus {
  if (result === null) {
    return prefs.token !== undefined ? "disconnected" : "notFound";
  }
  if (result.compat !== "ok") return result.compat;
  return result.verified ? "connected" : "unpaired";
}

/** Human-readable name of the indexer serving searches, for the status line. */
export function activeIndexerName(ping: PingResponse): string {
  const idx = ping.indexers.find((i) => i.id === ping.defaultIndexer);
  return idx?.name ?? "";
}

// ── Constants ────────────────────────────────────────────────────────────────

/** Releases page filtered to companion releases (the repo also publishes the app there). */
const RELEASES_URL =
  "https://github.com/DoubleGremlin181/fast-travel-app/releases?q=Companion&expanded=true";

const RAW_BASE = "https://raw.githubusercontent.com/DoubleGremlin181/fast-travel-app/main/companion";

/** One-line installers: download the latest companion, check it, start it. */
export const INSTALL_COMMANDS: Record<"windows" | "macos" | "linux", string> = {
  macos: `curl -fsSL ${RAW_BASE}/install.sh | bash`,
  linux: `curl -fsSL ${RAW_BASE}/install.sh | bash`,
  windows: `irm ${RAW_BASE}/install.ps1 | iex`,
};

/** How often the screen re-probes while waiting for the companion to appear or be paired. */
const POLL_MS = 2500;

// ── Screen entry point ───────────────────────────────────────────────────────

export async function renderLocalSearch(main: HTMLElement): Promise<void> {
  main.appendChild(
    screenHeader(
      "Local Search",
      "Search files on this computer with the ‘s’ command. Needs the Fast Travel Companion, a small program that runs on your computer.",
    ),
  );

  const contentArea = el("div", null);
  main.appendChild(contentArea);

  let lastStatus: CompanionStatus | null = null;
  let pollTimer: ReturnType<typeof setTimeout> | undefined;

  await loadAndRender(true);

  /**
   * While the companion is missing or unpaired, keep probing so the screen
   * moves on by itself when the user starts or pairs it. Polling re-renders
   * only when the status changes, so a code being typed is never wiped.
   */
  function schedulePoll(): void {
    if (pollTimer !== undefined) clearTimeout(pollTimer);
    if (lastStatus === "connected") return;
    pollTimer = setTimeout(() => {
      if (!contentArea.isConnected) return; // user left the screen
      void loadAndRender(false);
    }, POLL_MS);
  }

  async function loadAndRender(showSpinner: boolean): Promise<void> {
    if (showSpinner) {
      contentArea.replaceChildren();
      contentArea.appendChild(buildLoadingCard());
    }

    const [discoverResult, prefs, config] = await Promise.all([
      companionClient.discover(),
      getLocalSearchPrefs(),
      getConfig(),
    ]);

    const status = deriveStatus(discoverResult, prefs);
    if (!showSpinner && status === lastStatus) {
      schedulePoll();
      return;
    }
    lastStatus = status;
    const collision = config !== null ? configHasSTrigger(config) : false;
    const os = detectOS(navigator.userAgent);

    contentArea.replaceChildren();

    // 1. Companion status card (always shown)
    contentArea.appendChild(
      buildStatusCard(status, discoverResult, os, () => void loadAndRender(true), async (token) => {
        // Pairing is the user saying "I want this": switch the feature on too,
        // unless their config already uses the ‘s’ keyword.
        await setLocalSearchPrefs(collision ? { token } : { token, enabled: true });
        await loadAndRender(true);
      }),
    );

    // 2. Collision error banner (shown when 's' is already a command trigger)
    if (collision) {
      contentArea.appendChild(buildCollisionBanner());
    }

    // 3. Enable toggle card
    contentArea.appendChild(
      buildEnableCard(status, collision, prefs, async (enabled) => {
        await setLocalSearchPrefs({ enabled });
      }),
    );

    // 4. Capability-gated defaults (only when connected)
    if (status === "connected" && discoverResult !== null) {
      contentArea.appendChild(
        buildDefaultsCard(discoverResult.ping, prefs, discoverResult.port, () => void loadAndRender(true)),
      );
    }
    schedulePoll();
  }
}

// ── Card builders ────────────────────────────────────────────────────────────

function buildLoadingCard(): HTMLElement {
  const body = el(
    "div",
    { class: "card-body", style: "display:flex;align-items:center;gap:10px;" },
    el("span", { class: "spinner" }),
    "Discovering companion…",
  );
  const section = el("section", { class: "card" });
  section.appendChild(el("div", { class: "card-header" }, "Companion status"));
  section.appendChild(body);
  return section;
}

function buildStatusCard(
  status: CompanionStatus,
  result: DiscoverResult | null,
  os: "windows" | "macos" | "linux",
  onRetry: () => void,
  onPaired: (token: string) => Promise<void>,
): HTMLElement {
  const section = el("section", { class: "card" });
  section.appendChild(el("div", { class: "card-header" }, "Companion status"));

  const body = el("div", { class: "card-body" });

  const STATUS_TEXT: Record<CompanionStatus, string> = {
    notFound: "Companion not installed or not running.",
    unpaired: "Companion found — enter its code to connect.",
    connected: "Connected ✓",
    disconnected: "Companion is not running.",
    companionTooOld: "The companion on this computer is too old for this version of Fast Travel.",
    extensionTooOld: "The companion on this computer is newer than this version of Fast Travel understands.",
  };
  const STATUS_CLASS: Record<CompanionStatus, string> = {
    notFound: "status",
    unpaired: "status",
    connected: "status success",
    disconnected: "status error",
    companionTooOld: "status error",
    extensionTooOld: "status error",
  };

  // role=status so a screen reader hears the state change when polling moves it on.
  body.appendChild(el("div", { class: STATUS_CLASS[status], role: "status" }, STATUS_TEXT[status]));

  if (status === "notFound") {
    body.appendChild(buildInstallGuide(os));
    body.appendChild(
      el("p", { class: "form-hint", style: "margin-top:10px;" }, "This page updates by itself once the companion is running."),
    );
  } else if (status === "disconnected") {
    body.appendChild(
      el(
        "p",
        { class: "form-hint", style: "margin-top:8px;" },
        "Start Fast Travel Companion again (it normally starts when you log in). If you removed it, reinstall it:",
      ),
    );
    body.appendChild(buildInstallGuide(os));
    body.appendChild(el("div", { class: "btn-row" }, mkBtn("Retry", "primary", onRetry)));
  } else if (status === "unpaired" && result !== null) {
    body.appendChild(buildPairingActions(result.port, onPaired));
  } else if (status === "connected" && result !== null) {
    const indexer = activeIndexerName(result.ping);
    body.appendChild(
      el(
        "p",
        { class: "form-hint", style: "margin-top:6px;" },
        `Companion ${result.ping.version}${indexer ? ` · searching with ${indexer}` : " · no file index found on this computer"}. ` +
          "To disconnect this browser, run the companion again and use its setup page.",
      ),
    );
    // Filled in if a newer companion has been published (checked at most daily).
    const updateHint = el("p", { class: "form-hint ls-update-hint", role: "status", style: "margin-top:6px;" });
    body.appendChild(updateHint);
    const current = result.ping.version;
    void newestCompanionVersion().then((latest) => {
      if (isCompanionOutdated(current, latest)) {
        updateHint.textContent =
          `Companion ${latest} is available. Run the companion again (or use its tray icon) ` +
          "to open its setup page, then choose Check for updates.";
      }
    });
  } else if (status === "companionTooOld") {
    body.appendChild(el("p", { class: "form-hint", style: "margin-top:8px;" }, "Update the companion:"));
    body.appendChild(buildInstallGuide(os));
  } else if (status === "extensionTooOld") {
    body.appendChild(
      el("p", { class: "form-hint", style: "margin-top:8px;" }, "Update the Fast Travel extension to use local search."),
    );
  }

  section.appendChild(body);
  return section;
}

function buildPairingActions(port: number, onPaired: (token: string) => Promise<void>): HTMLElement {
  const wrap = el("div", { class: "ls-pair" });
  const steps = el("ol", { class: "setup-steps" });
  steps.appendChild(
    el(
      "li",
      null,
      "Start Fast Travel Companion again (run the program, or the install command). It opens its setup page with a 6-digit code.",
    ),
  );
  steps.appendChild(el("li", null, "Type the code here:"));
  wrap.appendChild(steps);

  const input = el("input", {
    type: "text",
    id: "ls-pair-code",
    class: "ls-pair-code",
    inputmode: "numeric",
    autocomplete: "off",
    maxlength: "6",
    placeholder: "000000",
    "aria-label": "Pairing code from the companion's setup page",
  });
  const pairBtn = el("button", { class: "primary", type: "submit" }, "Pair");
  const error = el("div", { class: "ls-pair-error", role: "alert" });
  const form = el("form", { class: "btn-row ls-pair-form" }, input, pairBtn);
  wrap.appendChild(form);
  wrap.appendChild(error);

  form.addEventListener("submit", (e) => {
    e.preventDefault();
    const code = input.value.replace(/\D/g, "");
    if (code.length !== 6) {
      error.textContent = "Enter the 6 digits shown on the companion's setup page.";
      input.focus();
      return;
    }
    error.textContent = "";
    pairBtn.disabled = true;
    pairBtn.textContent = "Pairing…";
    companionClient
      .pair(port, clientName(), code)
      .then(onPaired)
      .catch((err: unknown) => {
        const errCode = err instanceof companionClient.CompanionError ? err.code : "network";
        error.textContent =
          errCode === "bad_code"
            ? "That code doesn't match. Check the companion's setup page and try again."
            : errCode === "pairing_closed"
              ? "That code has expired or was already used. Run the companion again for a new one."
              : errCode === "network"
                ? "Could not reach the companion. Is it still running?"
                : `Pairing failed: ${(err as Error).message}`;
        pairBtn.disabled = false;
        pairBtn.textContent = "Pair";
        input.select();
      });
  });
  return wrap;
}

/** Name shown for this browser on the companion's "Connected browsers" list. */
function clientName(): string {
  const ua = navigator.userAgent;
  const browser = /Firefox\//.test(ua) ? "Firefox" : /Edg\//.test(ua) ? "Edge" : /Chrome\//.test(ua) ? "Chrome" : "Browser";
  return `Fast Travel (${browser})`;
}

export function buildInstallGuide(os: "windows" | "macos" | "linux"): HTMLElement {
  const wrap = el("div", { class: "ls-install-guide" });
  wrap.appendChild(el("div", { class: "ls-install-title" }, "Install the Fast Travel Companion"));

  const command = INSTALL_COMMANDS[os];
  const where = os === "windows" ? "PowerShell" : "Terminal";
  wrap.appendChild(
    el("p", { class: "form-hint", style: "margin-top:6px;" }, `Paste this into ${where}. It downloads the latest companion, checks it and starts it:`),
  );

  const code = el("code", null, command);
  const copyBtn = el("button", { type: "button", class: "ls-copy-btn" }, "Copy");
  copyBtn.addEventListener("click", () => {
    void navigator.clipboard.writeText(command).then(() => {
      copyBtn.textContent = "Copied";
      setTimeout(() => (copyBtn.textContent = "Copy"), 1500);
    });
  });
  wrap.appendChild(el("div", { class: "ls-install-cmd" }, code, copyBtn));

  const notes: Record<typeof os, string> = {
    windows:
      "Searches use Windows Search, or Everything if its ‘es’ command-line tool is installed. " +
      "If you download the .exe by hand instead, Windows SmartScreen may warn about an unknown publisher: choose More info → Run anyway.",
    macos:
      "Searches use Spotlight. If macOS asks whether the companion may access Desktop, Documents or Downloads, allow it — files it cannot read are left out of results.",
    linux:
      "Searches use KDE Baloo, GNOME Tracker or plocate, whichever is installed. If none is, install plocate (for example: sudo apt install plocate).",
  };
  wrap.appendChild(el("p", { class: "form-hint", style: "margin-top:8px;" }, notes[os]));

  const manual = el("p", { class: "form-hint", style: "margin-top:8px;" });
  manual.appendChild(document.createTextNode("Prefer to download it yourself? Get the file for your system from the "));
  manual.appendChild(el("a", { href: RELEASES_URL, target: "_blank", rel: "noopener noreferrer" }, "companion releases"));
  manual.appendChild(document.createTextNode(" and run it."));
  wrap.appendChild(manual);

  wrap.appendChild(
    el(
      "p",
      { class: "form-hint", style: "margin-top:8px;" },
      "The companion starts when you log in, listens only on this computer and never connects to the internet. " +
        "Its setup page lists connected browsers and lets you stop or remove it.",
    ),
  );
  return wrap;
}

function buildCollisionBanner(): HTMLElement {
  const banner = el("div", { class: "ls-banner ls-banner-error" });
  banner.appendChild(el("strong", null, "Keyword conflict:"));
  banner.appendChild(
    document.createTextNode(
      " The ‘s’ keyword is already used by a command in your config. " +
        "Rename or remove that command to use Local Search.",
    ),
  );
  return banner;
}

function buildEnableCard(
  status: CompanionStatus,
  collision: boolean,
  prefs: { enabled: boolean },
  onToggle: (enabled: boolean) => Promise<void>,
): HTMLElement {
  const canEnable = status === "connected" && !collision;

  const subtitle =
    status !== "connected"
      ? "Connect the companion daemon to enable."
      : collision
        ? "Resolve the keyword conflict above to enable."
        : "Type ‘s <query>’ in the new tab page to search files.";

  const checkbox = el("input", {
    type: "checkbox",
    id: "ls-enable",
    class: "toggle-input",
    "aria-label": "Enable Local Search",
  });
  checkbox.checked = prefs.enabled && canEnable;
  checkbox.disabled = !canEnable;

  checkbox.addEventListener("change", () => {
    const next = checkbox.checked;
    onToggle(next).catch((err: unknown) => {
      checkbox.checked = !next; // revert on failure
      showSnackbar({ message: `Failed to save: ${(err as Error).message}` });
    });
  });

  const toggleLabel = el(
    "label",
    { class: "toggle-switch" },
    checkbox,
    el("span", { class: "toggle-track" }),
  );

  const section = el("section", { class: "card" });
  section.appendChild(el("div", { class: "card-header" }, "Local Search"));

  const row = el("div", { class: "card-row" });
  const rowMain = el("div", { class: "card-row-main" });
  rowMain.appendChild(el("div", { class: "card-row-title" }, "Enable Local Search"));
  rowMain.appendChild(el("div", { class: "card-row-subtitle" }, subtitle));
  row.appendChild(rowMain);
  row.appendChild(toggleLabel);
  section.appendChild(row);

  return section;
}

function buildDefaultsCard(
  ping: PingResponse,
  prefs: { queryMode: "simple" | "wildcard" | "regex"; filters: { content?: boolean }; token?: string },
  port: number,
  onIndexChanged: () => void,
): HTMLElement {
  const body = el("div", { class: "card-body" });

  // ── Search index selector ──────────────────────────────────────────────────
  // Only worth showing when there is a choice to make.
  const usable = ping.indexers.filter((i) => i.available);
  if (usable.length > 1 && prefs.token) {
    const token = prefs.token;
    const row = el("div", { class: "form-row" });
    row.appendChild(el("label", { class: "form-label", for: "ls-indexer" }, "Search index"));
    const select = el("select", { id: "ls-indexer" });
    const auto = activeIndexerName(ping);
    const chosen = ping.preferredIndexer ?? "";
    const autoOpt = el("option", { value: "" }, chosen === "" && auto ? `Automatic (${auto})` : "Automatic");
    if (chosen === "") autoOpt.selected = true;
    select.appendChild(autoOpt);
    for (const idx of usable) {
      const opt = el("option", { value: idx.id }, idx.name);
      if (idx.id === chosen) opt.selected = true;
      select.appendChild(opt);
    }
    select.addEventListener("change", () => {
      select.disabled = true;
      companionClient
        .setPreferredIndexer(port, token, select.value)
        .then(onIndexChanged)
        .catch((err: unknown) => {
          showSnackbar({ message: `Could not change the index: ${(err as Error).message}` });
          select.value = chosen;
          select.disabled = false;
        });
    });
    row.appendChild(select);
    row.appendChild(
      el(
        "div",
        { class: "form-hint" },
        "Which file index on this computer answers searches. They differ in what they cover and how fast they are.",
      ),
    );
    body.appendChild(row);
  }

  // ── Query mode selector ────────────────────────────────────────────────────
  const modeRow = el("div", { class: "form-row" });
  const modeLabel = el(
    "label",
    { class: "form-label", for: "ls-query-mode" },
    "Default query mode",
  );
  modeRow.appendChild(modeLabel);

  const modeSelect = el("select", { id: "ls-query-mode" });
  const hasRegex = regexAvailable(ping);

  const MODES: { value: "simple" | "wildcard" | "regex"; label: string }[] = [
    { value: "simple", label: "Simple" },
    { value: "wildcard", label: "Wildcard" },
    { value: "regex", label: "Regex" },
  ];

  for (const { value, label } of MODES) {
    const isRegexOpt = value === "regex";
    const opt = el("option", { value }, label);
    if (isRegexOpt && !hasRegex) {
      opt.disabled = true;
      opt.title = "Not supported by your indexer.";
    }
    if (value === prefs.queryMode) opt.selected = true;
    modeSelect.appendChild(opt);
  }

  modeSelect.addEventListener("change", () => {
    void setLocalSearchPrefs({
      queryMode: modeSelect.value as "simple" | "wildcard" | "regex",
    });
  });
  modeRow.appendChild(modeSelect);

  if (!hasRegex) {
    modeRow.appendChild(
      el(
        "div",
        { class: "form-hint" },
        "Regex mode is not supported by your current indexer.",
      ),
    );
  }
  body.appendChild(modeRow);

  // ── Content search toggle (only when the default indexer supports it) ──────
  if (contentAvailable(ping)) {
    const contentRow = el("div", { class: "card-row", style: "border-top:1px solid var(--border);margin-top:12px;" });

    const rowMain = el("div", { class: "card-row-main" });
    rowMain.appendChild(
      el("div", { class: "card-row-title" }, "Search file contents"),
    );
    rowMain.appendChild(
      el(
        "div",
        { class: "card-row-subtitle" },
        "Include file contents in search results (slower).",
      ),
    );

    const contentCheck = el("input", { type: "checkbox", id: "ls-content", class: "toggle-input" });
    contentCheck.checked = prefs.filters.content === true;
    contentCheck.addEventListener("change", () => {
      void setLocalSearchPrefs({ filters: { content: contentCheck.checked } });
    });

    const contentLabel = el(
      "label",
      { class: "toggle-switch" },
      contentCheck,
      el("span", { class: "toggle-track" }),
    );

    contentRow.appendChild(rowMain);
    contentRow.appendChild(contentLabel);
    body.appendChild(contentRow);
  }

  return card("Defaults", body);
}

// ── DOM utilities ────────────────────────────────────────────────────────────

function mkBtn(
  text: string,
  variant: "primary" | "ghost" | undefined,
  onClick: () => void,
): HTMLButtonElement {
  const btn = el("button", { type: "button", class: variant }, text);
  btn.addEventListener("click", onClick);
  return btn;
}
