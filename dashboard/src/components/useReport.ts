import { useEffect, useState } from "react";
import { api, isRunnable } from "../api";
import type { Report } from "../types";

export interface ReportState<T = unknown> { loading: boolean; error: string | null; data: T | null }

/** Runs a report against the project; re-runs whenever the query changes (not when only its colours do). */
export function useReport<T>(project: string, report: Report, run: number = 0): ReportState<T> {
  const [state, setState] = useState<ReportState<T>>({ loading: false, error: null, data: null });
  const key = JSON.stringify({ ...report, colors: undefined });
  useEffect(() => {
    if (!isRunnable(report)) { setState({ loading: false, error: null, data: null }); return; }
    let live = true;
    setState((s) => ({ ...s, loading: true, error: null }));
    api.query<T>(project, report)
      .then((data) => live && setState({ loading: false, error: null, data }))
      .catch((e: Error) => live && setState({ loading: false, error: e.message, data: null }));
    return () => { live = false; };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [project, key, run]);
  return state;
}
