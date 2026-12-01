import type { EventContext } from "@infooverload/core";

export function browserContext(appVersion: string): EventContext {
  const ua = typeof navigator !== "undefined" ? navigator.userAgent : "";
  return {
    platform: "web",
    app_version: appVersion,
    os_version: detectOS(ua),
    device_model: detectDevice(ua),
  };
}

export function detectOS(ua: string): string {
  let m: RegExpMatchArray | null;
  if ((m = ua.match(/Windows NT ([\d.]+)/))) return `Windows ${m[1]}`;
  if ((m = ua.match(/(?:iPhone|iPad|iPod).*? OS ([\d_]+)/))) return `iOS ${m[1]!.replace(/_/g, ".")}`;
  if ((m = ua.match(/Android ([\d.]+)/))) return `Android ${m[1]}`;
  if ((m = ua.match(/Mac OS X ([\d_.]+)/))) return `macOS ${m[1]!.replace(/_/g, ".")}`;
  if (/CrOS/.test(ua)) return "ChromeOS";
  if (/Linux/.test(ua)) return "Linux";
  return "unknown";
}

export function detectDevice(ua: string): string {
  if (/iPad|Tablet/.test(ua) || (/Android/.test(ua) && !/Mobile/.test(ua))) return "tablet";
  if (/Mobi|iPhone|iPod/.test(ua)) return "mobile";
  return "desktop";
}

export function pageProps(): Record<string, string> {
  if (typeof location === "undefined") return {};
  return {
    url: location.href,
    path: location.pathname,
    search: location.search,
    referrer: typeof document !== "undefined" ? document.referrer : "",
    title: typeof document !== "undefined" ? document.title : "",
  };
}
