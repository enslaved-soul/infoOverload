import type { Props } from "@infooverload/core";

export const UTM_KEYS = ["utm_source", "utm_medium", "utm_campaign", "utm_term", "utm_content"] as const;
/** Kept as initial_* for the first visit: enough to attribute a user without copying every tag. */
const FIRST_TOUCH_KEYS = ["utm_source", "utm_medium", "utm_campaign", "referring_domain"] as const;

/**
 * Where a visit came from, read from the page it landed on: utm_* tags from the URL, and the referring site's
 * domain ("direct" with no referrer). A referrer on the same site (a session that timed out mid-visit) is
 * left out rather than reported as a source.
 */
export function landingTouch(href: string, referrer: string): Record<string, string> {
  const out: Record<string, string> = {};
  let url: URL;
  try {
    url = new URL(href);
  } catch {
    return out;
  }
  for (const k of UTM_KEYS) {
    const v = url.searchParams.get(k)?.trim();
    if (v) out[k] = v.slice(0, 200);
  }
  if (!referrer) {
    out.referring_domain = "direct";
  } else {
    try {
      const host = new URL(referrer).hostname.replace(/^www\./, "");
      if (host && host !== url.hostname.replace(/^www\./, "")) out.referring_domain = host;
    } catch {
      // not a URL: leave it out
    }
  }
  return out;
}

/** The first-touch properties (initial_*) for a landing touch. */
export function firstTouch(touch: Record<string, string>): Record<string, string> {
  const out: Record<string, string> = {};
  for (const k of FIRST_TOUCH_KEYS) if (touch[k]) out[`initial_${k}`] = touch[k];
  return out;
}

export function parseStored(raw: string | null): Props | null {
  if (!raw) return null;
  try {
    const v = JSON.parse(raw);
    return v && typeof v === "object" ? (v as Props) : null;
  } catch {
    return null;
  }
}
