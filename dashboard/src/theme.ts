import { useEffect, useState } from "react";

// Categorical palette, fixed slot order (validated for adjacent-pair CVD separation). Never cycled:
// breakdowns are capped at 8 series by folding the rest into "Other" server-side (max 10 → we show 8).
export const SERIES_LIGHT = ["#257de0", "#f47230", "#00b894", "#f2a600", "#ee7fac", "#008a17", "#6a4ce2", "#ec4647"];
export const SERIES_DARK = ["#338ced", "#e76624", "#00a888", "#d28e05", "#e24d8b", "#0aac23", "#9887ef", "#eb6263"];

// Ordinal blue ramp for funnel steps (light end no lighter than step 250 so the first bar clears 2:1).
export const FUNNEL_LIGHT = ["#84b9f3", "#519ced", "#2370cd", "#1757ac", "#0e3d7e"];
export const FUNNEL_DARK = ["#519ced", "#338ced", "#257de0", "#2370cd", "#1b64be"];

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
