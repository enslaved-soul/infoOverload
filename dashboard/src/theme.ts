import { useEffect, useState } from "react";

// Categorical palette, fixed slot order (validated for adjacent-pair CVD separation). Never cycled:
// breakdowns are capped at 8 series by folding the rest into "Other" server-side (max 10 → we show 8).
// The first three slots are the brand triad (blue, orange, teal) used across the UI as well.
export const SERIES_LIGHT = ["#257de0", "#f47230", "#00b894", "#f2a600", "#ee7fac", "#008a17", "#6a4ce2", "#ec4647"];
export const SERIES_DARK = ["#338ced", "#e76624", "#00a888", "#d28e05", "#e24d8b", "#0aac23", "#9887ef", "#eb6263"];
export const SWATCH_NAMES = ["Blue", "Orange", "Teal", "Amber", "Pink", "Green", "Violet", "Red"];

/** Slot used by default for single-hue marks: funnel bars (teal) and the retention heatmap (blue). */
export const FUNNEL_SLOT = 2;
export const RETENTION_SLOT = 0;

const SURFACE = { light: "#ffffff", dark: "#191919" };

export function useDark(): boolean {
  const q = typeof window !== "undefined" ? window.matchMedia("(prefers-color-scheme: dark)") : null;
  const [dark, setDark] = useState(q?.matches ?? false);
  useEffect(() => {
    if (!q) return;
    const on = (e: MediaQueryListEvent) => setDark(e.matches);
    q.addEventListener("change", on);
    return () => q.removeEventListener("change", on);
  }, [q]);
  return dark;
}

export const useSeriesColors = () => (useDark() ? SERIES_DARK : SERIES_LIGHT);

/** Colours people picked for a report, keyed by series (metric letter, breakdown value, step…). */
export type ColorMap = Record<string, string>;
export type OnColor = (key: string, color: string | null) => void;

export const isHex = (s: unknown): s is string => typeof s === "string" && /^#[0-9a-f]{6}$/i.test(s);

/**
 * A palette colour is stored as its light-mode hex and shown as its dark-mode step in dark mode, so a picked
 * swatch stays tuned to both themes. A custom colour is used as is.
 */
export function shown(hex: string, dark: boolean): string {
  const i = SERIES_LIGHT.indexOf(hex.toLowerCase());
  return dark && i >= 0 ? SERIES_DARK[i] : hex;
}

/** Resolves the colour for a series: the person's pick if any, otherwise the palette slot. */
export function useColorFor(colors: ColorMap | undefined) {
  const dark = useDark();
  const palette = dark ? SERIES_DARK : SERIES_LIGHT;
  return (key: string, slot: number) => {
    const c = colors?.[key];
    return isHex(c) ? shown(c, dark) : palette[slot % palette.length];
  };
}

const rgb = (h: string) => [1, 3, 5].map((i) => parseInt(h.slice(i, i + 2), 16));
const lum = (h: string) => {
  const [r, g, b] = rgb(h).map((v) => { const s = v / 255; return s <= 0.03928 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4; });
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
};
const contrast = (a: string, b: string) => { const [x, y] = [lum(a), lum(b)].sort((p, q) => q - p); return (x + 0.05) / (y + 0.05); };

/** `hex` mixed into the chart surface at `t` (0 = surface, 1 = full colour), for heatmap cells. */
export function mixWithSurface(hex: string, t: number, dark: boolean): string {
  const s = rgb(dark ? SURFACE.dark : SURFACE.light), c = rgb(hex);
  return "#" + c.map((v, i) => Math.round(s[i] + (v - s[i]) * t).toString(16).padStart(2, "0")).join("");
}

/** Whichever text ink reads better on a filled cell. */
export const inkOn = (bg: string) => (contrast(bg, "#ffffff") >= contrast(bg, "#191919") ? "#ffffff" : "#191919");
