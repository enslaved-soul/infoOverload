import { useEffect, useState } from "react";
import { api, isRunnable } from "../api";
import type { Report, ReportType } from "../types";

export interface ReportState<T = unknown> { loading: boolean; error: string | null; data: T | null }

/**
 * Runs a report against the project; re-runs whenever the query changes (not when only its colours or the
 * line/bar/table view do). While a new result loads the previous one stays on screen, but only for the same
 * report type: another type's result has a different shape.
 */
export function useReport<T>(project: string, report: Report, run: number = 0): ReportState<T> {
  const [state, setState] = useState<ReportState<T> & { type?: ReportType }>({ loading: false, error: null, data: null });
  const key = JSON.stringify({ ...report, colors: undefined, trends: { ...report.trends, view: report.trends.view === "ranking" } });
  useEffect(() => {
    if (!isRunnable(report)) { setState({ loading: false, error: null, data: null }); return; }
    let live = true;
    setState((s) => ({ ...s, loading: true, error: null }));
    const type = report.type;
    api.query<T>(project, report)
      .then((data) => live && setState({ loading: false, error: null, data, type }))
      .catch((e: Error) => live && setState({ loading: false, error: e.message, data: null }));
    return () => { live = false; };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [project, key, run]);
  return { loading: state.loading, error: state.error, data: state.type === report.type ? state.data : null };
}
