import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { zonedDate, zonedMidnight } from "../zone";
import { MAX_DAYS, PRESETS, parseRange, rangeLabel, validRange, windowLabel, type TimeRange, type Unit } from "../range";

const PANEL_W = 300;
type Mode = "last" | "between" | "since";
const today = () => zonedDate(Date.now());
const daysAgo = (n: number) => zonedDate(zonedMidnight(Date.now(), -n));

/**
 * Date range control: the common presets in one click, or a custom range (the last N hours/days/weeks/months,
 * between two dates, or since a date). Shows the exact window (in the project time zone) the choice resolves to before applying it.
 */
export function RangePicker({ value, onChange, align = "left" }: { value: TimeRange; onChange: (r: TimeRange) => void; align?: "left" | "right" }) {
  const [open, setOpen] = useState(false);
  const [pos, setPos] = useState({ top: 0, left: 0 });
  const btn = useRef<HTMLButtonElement>(null);
  const panel = useRef<HTMLDivElement>(null);

  const p = parseRange(value);
  const [mode, setMode] = useState<Mode>(p?.kind === "between" ? "between" : p?.kind === "since" ? "since" : "last");
  const [n, setN] = useState(p?.kind === "last" ? String(p.n) : "14");
  const [unit, setUnit] = useState<Unit>(p?.kind === "last" ? p.unit : "day");
  const [from, setFrom] = useState(p?.kind === "between" || p?.kind === "since" ? p.from : daysAgo(29));
  const [to, setTo] = useState(p?.kind === "between" ? p.to : today());

  const custom: TimeRange = mode === "last" ? `last:${Math.max(0, Math.floor(Number(n) || 0))}:${unit}` : mode === "between" ? `${from}..${to}` : `${from}..`;
  const ok = validRange(custom);
  const why = ok ? "" : mode === "between" && from > to ? "The start is after the end." : `Pick a range of at most ${MAX_DAYS} days.`;

  // Below the button, or above it when there is no room below; always inside the window.
  useLayoutEffect(() => {
    if (!open || !btn.current) return;
    const r = btn.current.getBoundingClientRect();
    const h = panel.current?.offsetHeight ?? 360;
    const want = align === "right" ? r.right - PANEL_W : r.left;
    const below = r.bottom + 6;
    const top = below + h > window.innerHeight - 8 && r.top - 6 - h >= 8 ? r.top - 6 - h : Math.max(8, Math.min(below, window.innerHeight - h - 8));
    setPos({ top, left: Math.max(8, Math.min(want, window.innerWidth - PANEL_W - 8)) });
  }, [open, align, mode]);

  useEffect(() => {
    if (!open) return;
    const away = (e: MouseEvent | TouchEvent) => {
      const t = e.target as Node;
      if (!panel.current?.contains(t) && !btn.current?.contains(t)) setOpen(false);
    };
    const key = (e: KeyboardEvent) => { if (e.key === "Escape") { setOpen(false); btn.current?.focus(); } };
    const close = () => setOpen(false);
    document.addEventListener("mousedown", away);
    document.addEventListener("touchstart", away);
    document.addEventListener("keydown", key);
    window.addEventListener("resize", close);
    return () => {
      document.removeEventListener("mousedown", away);
      document.removeEventListener("touchstart", away);
      document.removeEventListener("keydown", key);
      window.removeEventListener("resize", close);
    };
  }, [open]);

  const pick = (r: TimeRange) => { onChange(r); setOpen(false); };

  return (
    <>
      <button ref={btn} type="button" className="range-btn" aria-haspopup="dialog" aria-expanded={open} onClick={() => setOpen((o) => !o)} title={windowLabel(value)}>
        <svg viewBox="0 0 16 16" aria-hidden="true"><rect x="2" y="3" width="12" height="11" rx="2" fill="none" stroke="currentColor" strokeWidth="1.4" /><path d="M2 6.5h12M5.5 1.5v3M10.5 1.5v3" stroke="currentColor" strokeWidth="1.4" /></svg>
        {rangeLabel(value)}
        <span className="caret" aria-hidden="true">▾</span>
      </button>
      {open && (
        <div ref={panel} className="range-pop" role="dialog" aria-label="Date range" style={{ top: pos.top, left: pos.left, width: PANEL_W }}>
          <div className="range-presets">
            {PRESETS.map(([k, l]) => (
              <button key={k} type="button" aria-pressed={value === k} onClick={() => pick(k)}>{l}</button>
            ))}
          </div>
          <div className="range-custom">
            <div className="label">Custom</div>
            <div className="seg" role="group" aria-label="Custom range type">
              <button type="button" aria-pressed={mode === "last"} onClick={() => setMode("last")}>Last</button>
              <button type="button" aria-pressed={mode === "between"} onClick={() => setMode("between")}>Between</button>
              <button type="button" aria-pressed={mode === "since"} onClick={() => setMode("since")}>Since</button>
            </div>
            {mode === "last" && (
              <div className="row">
                <input type="number" min={1} max={9999} value={n} onChange={(e) => setN(e.target.value)} aria-label="How many" style={{ width: 80 }} />
                <select value={unit} onChange={(e) => setUnit(e.target.value as Unit)} aria-label="Unit" style={{ flex: 1 }}>
                  <option value="hour">hours</option><option value="day">days</option><option value="week">weeks</option><option value="month">months</option>
                </select>
              </div>
            )}
            {mode === "between" && (
              <div className="row">
                <input type="date" value={from} max={to} onChange={(e) => setFrom(e.target.value)} aria-label="From" style={{ flex: 1 }} />
                <span className="muted">to</span>
                <input type="date" value={to} min={from} max={today()} onChange={(e) => setTo(e.target.value)} aria-label="To" style={{ flex: 1 }} />
              </div>
            )}
            {mode === "since" && (
              <input type="date" value={from} max={today()} onChange={(e) => setFrom(e.target.value)} aria-label="Since" style={{ width: "100%" }} />
            )}
            <div className="muted small range-window">{ok ? windowLabel(custom) : <span className="error">{why}</span>}</div>
            <button type="button" className="btn primary" style={{ width: "100%" }} disabled={!ok} onClick={() => pick(custom)}>Apply</button>
          </div>
        </div>
      )}
    </>
  );
}
