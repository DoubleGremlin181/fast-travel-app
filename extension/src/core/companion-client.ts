/**
 * HTTP client for the Fast Travel companion daemon.
 *
 * All network details (URL construction, auth headers, timeout) live here.
 * Callers receive typed results or a CompanionError — never raw Response
 * objects or URL strings.
 *
 * Token hygiene: the token is placed into the Authorization header only, and
 * only after the daemon on that port has proved it holds the same token (see
 * verifyCompanion). It is never logged or thrown in error messages.
 */

import type {
  PingResponse,
  SearchRequest,
  SearchResponse,
  ErrorCode,
  ErrorResponse,
} from "./companion-types.js";
import { getLocalSearchPrefs, setLocalSearchPrefs } from "./local-search-store.js";

// ── Constants ────────────────────────────────────────────────────────────────

/** Port range scanned by discover(). Companion default is 7333; scans up to 7343. */
export const DISCOVERY_PORTS: readonly number[] = [
  7333, 7334, 7335, 7336, 7337, 7338, 7339, 7340, 7341, 7342, 7343,
];

/** Per-port timeout for ping probes during discovery. */
export const PING_TIMEOUT_MS = 500;

/** Oldest and newest companion protocolVersion this extension can talk to. */
export const MIN_PROTOCOL_VERSION = 1;
export const MAX_PROTOCOL_VERSION = 1;

/** Whether a companion's protocol version is one this extension understands. */
export type Compatibility = "ok" | "companionTooOld" | "extensionTooOld";

export function compatibility(ping: PingResponse): Compatibility {
  if (ping.protocolVersion < MIN_PROTOCOL_VERSION) return "companionTooOld";
  if (ping.protocolVersion > MAX_PROTOCOL_VERSION) return "extensionTooOld";
  return "ok";
}

/** What discover() found on a port. */
export interface DiscoverResult {
  port: number;
  ping: PingResponse;
  /**
   * True when the daemon proved it holds this extension's token: it is the
   * companion we paired with, and the token is still valid. Only then is the
   * token sent to it.
   */
  verified: boolean;
  compat: Compatibility;
}

// ── Error class ──────────────────────────────────────────────────────────────

/**
 * Typed error thrown by all companion-client functions.
 *
 * - `code`: one of the protocol ErrorCode values, or `"network"` for
 *   fetch/timeout failures where no HTTP response was received.
 * - `errorResponse`: the parsed ErrorResponse body when the server returned one.
 */
export class CompanionError extends Error {
  constructor(
    public readonly code: ErrorCode | "network",
    message: string,
    public readonly errorResponse?: ErrorResponse,
  ) {
    super(message);
    this.name = "CompanionError";
  }
}

// ── Helpers ──────────────────────────────────────────────────────────────────

function baseUrl(port: number): string {
  return `http://127.0.0.1:${port}/v1`;
}

/**
 * Attempt a single /v1/ping on the given port. Returns the PingResponse on
 * success, or null if the port is unreachable, times out, or returns non-200.
 * With a nonce the companion adds a proof when this extension is paired.
 */
async function pingPort(port: number, nonce?: string): Promise<PingResponse | null> {
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), PING_TIMEOUT_MS);
  try {
    const url = nonce ? `${baseUrl(port)}/ping?c=${nonce}` : `${baseUrl(port)}/ping`;
    // POST when asking for a proof: the proof is keyed by our Origin, and
    // browsers leave the Origin header off an extension's GET requests.
    const res = await fetch(url, { signal: controller.signal, method: nonce ? "POST" : "GET" });
    if (!res.ok) return null;
    const body = (await res.json()) as PingResponse;
    if (!body || body.name !== COMPANION_NAME || typeof body.protocolVersion !== "number") return null;
    return body;
  } catch {
    return null;
  } finally {
    clearTimeout(timer);
  }
}

const COMPANION_NAME = "fast-travel-companion";

function randomNonce(): string {
  const bytes = new Uint8Array(16);
  crypto.getRandomValues(bytes);
  return Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
}

async function hmacHex(key: string, message: string): Promise<string> {
  const enc = new TextEncoder();
  const k = await crypto.subtle.importKey("raw", enc.encode(key), { name: "HMAC", hash: "SHA-256" }, false, ["sign"]);
  const sig = await crypto.subtle.sign("HMAC", k, enc.encode(message));
  return Array.from(new Uint8Array(sig), (b) => b.toString(16).padStart(2, "0")).join("");
}

/** Ports whose daemon has proved it holds the given token, this session. */
const trusted = new Map<number, string>();

/**
 * Ping a port with a fresh nonce and check the daemon's proof,
 * HMAC-SHA256(token, nonce). Something else listening on the companion's port
 * cannot produce it, so it never gets to see the token.
 */
async function verifyCompanion(port: number, token: string): Promise<PingResponse | null> {
  const nonce = randomNonce();
  const ping = await pingPort(port, nonce);
  if (ping === null || typeof ping.proof !== "string") return null;
  if (ping.proof !== (await hmacHex(token, nonce))) return null;
  trusted.set(port, token);
  return ping;
}

async function requireTrusted(port: number, token: string): Promise<void> {
  const known = trusted.get(port);
  if (known === token || known === ANY_TOKEN) return;
  if ((await verifyCompanion(port, token)) !== null) return;
  // Tell "nothing is listening" apart from "something is, but not our companion".
  if ((await pingPort(port)) === null) {
    throw new CompanionError("network", "The companion is not reachable.");
  }
  throw new CompanionError("unauthorized", "This browser is not paired with the companion on this computer.");
}

/** Test hook: treat a port as verified for a token without a network round trip. */
export function _trustForTest(port: number, token: string): void {
  trusted.set(port, token);
}

/** Test hook: treat a port as verified whatever token is used. */
export function _trustAnyTokenForTest(port: number): void {
  trusted.set(port, ANY_TOKEN);
}

/** Never a real token (tokens are hex); only _trustAnyTokenForTest stores it. */
const ANY_TOKEN = "\u0000any";

/** Test hook: forget every verified port. */
export function _resetTrustForTest(): void {
  trusted.clear();
}

/**
 * Parse the error body from a failed response, returning undefined if it
 * cannot be read or is not a valid ErrorResponse shape.
 */
async function parseErrorBody(res: Response): Promise<ErrorResponse | undefined> {
  try {
    const body = await res.json();
    if (body && typeof body.error === "string" && typeof body.message === "string") {
      return body as ErrorResponse;
    }
  } catch {
    // ignore
  }
  return undefined;
}

// ── Public API ───────────────────────────────────────────────────────────────

/**
 * Find the companion by probing the last-known port, then ports 7333–7343.
 *
 * When this browser is paired, a port only counts as the companion if it
 * passes verifyCompanion; all ports are scanned for one that does before
 * settling for an unverified responder (which is shown as "needs pairing" and
 * is never sent the token). The found port is cached in prefs.
 */
export async function discover(): Promise<DiscoverResult | null> {
  const prefs = await getLocalSearchPrefs();
  const ports =
    prefs.port !== undefined
      ? [prefs.port, ...DISCOVERY_PORTS.filter((p) => p !== prefs.port)]
      : [...DISCOVERY_PORTS];

  let fallback: DiscoverResult | null = null;
  for (const port of ports) {
    if (prefs.token) {
      const ping = await verifyCompanion(port, prefs.token);
      if (ping !== null) {
        if (port !== prefs.port) await setLocalSearchPrefs({ port });
        return { port, ping, verified: true, compat: compatibility(ping) };
      }
      trusted.delete(port);
    }
    if (fallback === null) {
      const ping = await pingPort(port);
      if (ping !== null) {
        fallback = { port, ping, verified: false, compat: compatibility(ping) };
        if (!prefs.token) break; // nothing to verify: first responder is it
      }
    }
  }
  if (fallback !== null && fallback.port !== prefs.port) {
    await setLocalSearchPrefs({ port: fallback.port });
  }
  return fallback;
}

/**
 * Pair with the companion using the code shown on its setup page.
 *
 * @returns The Bearer token to use in subsequent authenticated calls.
 * @throws CompanionError  code "bad_code" | "pairing_closed" | "network" | other ErrorCode.
 */
export async function pair(port: number, clientName: string, code: string): Promise<string> {
  let res: Response;
  try {
    res = await fetch(`${baseUrl(port)}/pair`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ clientName, code }),
    });
  } catch (e) {
    throw new CompanionError("network", (e as Error).message);
  }

  if (!res.ok) {
    const errBody = await parseErrorBody(res);
    const code: ErrorCode =
      errBody?.error ?? (res.status === 403 ? "pairing_closed" : "internal");
    throw new CompanionError(code, errBody?.message ?? `HTTP ${res.status}`, errBody);
  }

  const body = (await res.json()) as { token: string };
  // The companion that just issued the token is by definition the right one.
  trusted.set(port, body.token);
  return body.token;
}

/**
 * Execute a file search against the companion.
 *
 * @param port   Active companion port.
 * @param token  Bearer token from pair().
 * @param req    Search parameters (query, mode, sort, filters, pagination).
 * @throws CompanionError  code "unauthorized" (401 — re-pair required) | "network" | other ErrorCode.
 */
export async function search(
  port: number,
  token: string,
  req: SearchRequest,
): Promise<SearchResponse> {
  await requireTrusted(port, token);
  let res: Response;
  try {
    res = await fetch(`${baseUrl(port)}/search`, {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        Authorization: `Bearer ${token}`,
      },
      body: JSON.stringify(req),
    });
  } catch (e) {
    throw new CompanionError("network", (e as Error).message);
  }

  if (res.status === 401) {
    const errBody = await parseErrorBody(res);
    throw new CompanionError("unauthorized", errBody?.message ?? "Unauthorized", errBody);
  }

  if (!res.ok) {
    const errBody = await parseErrorBody(res);
    const code: ErrorCode = errBody?.error ?? "internal";
    throw new CompanionError(code, errBody?.message ?? `HTTP ${res.status}`, errBody);
  }

  return (await res.json()) as SearchResponse;
}

/**
 * Ask the companion to open (or reveal) a file in the OS file manager.
 *
 * @param port    Active companion port.
 * @param token   Bearer token from pair().
 * @param path    Absolute path of the file or folder to open.
 * @param reveal  When true, reveal the item in the file manager rather than
 *                opening it directly.
 * @throws CompanionError on auth failure, network error, or other error code.
 */
export async function openFile(
  port: number,
  token: string,
  path: string,
  reveal = false,
): Promise<void> {
  await requireTrusted(port, token);
  let res: Response;
  try {
    res = await fetch(`${baseUrl(port)}/open`, {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        Authorization: `Bearer ${token}`,
      },
      body: JSON.stringify(reveal ? { path, reveal } : { path }),
    });
  } catch (e) {
    throw new CompanionError("network", (e as Error).message);
  }

  if (res.status === 401) {
    const errBody = await parseErrorBody(res);
    throw new CompanionError("unauthorized", errBody?.message ?? "Unauthorized", errBody);
  }

  if (!res.ok) {
    const errBody = await parseErrorBody(res);
    const code: ErrorCode = errBody?.error ?? "internal";
    throw new CompanionError(code, errBody?.message ?? `HTTP ${res.status}`, errBody);
  }
}

/**
 * Choose which index the companion searches with: one of the available
 * indexer ids from ping, or "" to let the companion pick.
 *
 * @throws CompanionError  "indexer_unavailable" when that index is not usable.
 */
export async function setPreferredIndexer(port: number, token: string, id: string): Promise<void> {
  await requireTrusted(port, token);
  let res: Response;
  try {
    res = await fetch(`${baseUrl(port)}/config`, {
      method: "POST",
      headers: { "Content-Type": "application/json", Authorization: `Bearer ${token}` },
      body: JSON.stringify({ preferredIndexer: id }),
    });
  } catch (e) {
    throw new CompanionError("network", (e as Error).message);
  }
  if (!res.ok) {
    const errBody = await parseErrorBody(res);
    const code: ErrorCode = errBody?.error ?? (res.status === 401 ? "unauthorized" : "internal");
    throw new CompanionError(code, errBody?.message ?? `HTTP ${res.status}`, errBody);
  }
}
