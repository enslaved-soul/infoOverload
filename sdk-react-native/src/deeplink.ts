import type { Props } from "@infooverload/core";

export const UTM_KEYS = ["utm_source", "utm_medium", "utm_campaign", "utm_term", "utm_content"] as const;
/** Kept as initial_* for the device's first session: enough to attribute an install without copying every tag. */
const FIRST_TOUCH_KEYS = ["utm_source", "utm_medium", "utm_campaign"] as const;

/** The slice of react-native's Linking that we use. */
export interface LinkingLike {
  getInitialURL(): Promise<string | null>;
  addEventListener(type: "url", listener: (event: { url: string }) => void): { remove(): void };
}

export interface DeepLink {
  /** The link without its query string, fragment or credentials, e.g. myapp://product/42. */
  link: string;
  /** utm_* tags, plus any parameters the app chose to keep (deepLinkParams). */
  params: Record<string, string>;
}

const decode = (s: string): string => {
  try {
    return decodeURIComponent(s.replace(/\+/g, " "));
  } catch {
    return s;
  }
};

/**
 * Reads a deep link (custom scheme or universal/app link). React Native's URL implementation doesn't support
 * query parameters, so the link is parsed by hand. Only utm_* and the `keep` parameters are read: links often
 * carry tokens (sign-in, password reset) that must not end up in analytics, so the rest of the query is dropped.
 */
export function parseDeepLink(raw: string, keep: readonly string[] = []): DeepLink | null {
  const s = typeof raw === "string" ? raw.trim() : "";
  if (!s) return null;
  const hash = s.indexOf("#");
  const noHash = hash >= 0 ? s.slice(0, hash) : s;
  const q = noHash.indexOf("?");
  const base = (q >= 0 ? noHash.slice(0, q) : noHash).replace(/^([a-z][a-z0-9+.-]*:\/\/)[^/?#]*@/i, "$1");
  const params: Record<string, string> = {};
  if (q >= 0) {
    for (const part of noHash.slice(q + 1).split("&")) {
      const eq = part.indexOf("=");
      if (eq <= 0) continue;
      const key = decode(part.slice(0, eq)).trim();
      const value = decode(part.slice(eq + 1)).trim();
      const wanted = (UTM_KEYS as readonly string[]).includes(key) || keep.includes(key);
      if (wanted && value && !(key in params)) params[key] = value.slice(0, 200);
    }
  }
  return { link: base.slice(0, 500), params };
}

/** The utm_* tags of a link: what makes it a traffic source. */
export function utmOf(params: Record<string, string>): Props {
  const out: Props = {};
  for (const k of UTM_KEYS) if (params[k]) out[k] = params[k];
  return out;
}

/** The first-touch properties (initial_*) for a session's source. */
export function firstTouch(touch: Props): Props {
  const out: Props = {};
  for (const k of FIRST_TOUCH_KEYS) if (typeof touch[k] === "string" && touch[k]) out[`initial_${k}`] = touch[k];
  return out;
}

export function parseStored(raw: string | null): Record<string, unknown> | null {
  if (!raw) return null;
  try {
    const v = JSON.parse(raw);
    return v && typeof v === "object" ? (v as Record<string, unknown>) : null;
  } catch {
    return null;
  }
}
