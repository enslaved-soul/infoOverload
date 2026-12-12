import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { SERIES_LIGHT, SWATCH_NAMES, isHex, shown, useDark } from "../theme";

const PANEL_W = 196;

/**
 * A colour swatch that opens a small picker: the eight palette colours (tuned for both themes and colour-blind
 * safe next to each other), any custom colour, or back to the default. `children` is the trigger's content.
 */
export function ColorPick({ label, value, current, onPick, children, className = "swatch-btn" }: {
  label: string;
  /** The stored pick, if any. */
  value?: string;
  /** The colour shown now (the pick or the default). */
  current: string;
  onPick: (color: string | null) => void;
  children?: ReactNode;
  className?: string;
}) {
  const dark = useDark();
  const [open, setOpen] = useState(false);
  const [pos, setPos] = useState({ top: 0, left: 0 });
  const btn = useRef<HTMLButtonElement>(null);
  const panel = useRef<HTMLDivElement>(null);

  useLayoutEffect(() => {
    if (!open || !btn.current) return;
    const r = btn.current.getBoundingClientRect();
    const left = Math.max(8, Math.min(r.left, window.innerWidth - PANEL_W - 8));
    const below = r.bottom + 6;
    const top = below + 150 > window.innerHeight ? Math.max(8, r.top - 156) : below;
    setPos({ top, left });
  }, [open]);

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
    window.addEventListener("scroll", close, true);
    window.addEventListener("resize", close);
    return () => {
      document.removeEventListener("mousedown", away);
      document.removeEventListener("touchstart", away);
      document.removeEventListener("keydown", key);
      window.removeEventListener("scroll", close, true);
      window.removeEventListener("resize", close);
    };
  }, [open]);

  const picked = isHex(value) ? value.toLowerCase() : "";
  return (
    <>
      <button ref={btn} type="button" className={className} aria-label={`Colour for ${label}`} aria-haspopup="dialog" aria-expanded={open}
        title="Change colour" onClick={() => setOpen((o) => !o)}>
        {children ?? <i style={{ background: current }} />}
      </button>
      {open && (
        <div ref={panel} className="color-pop" role="dialog" aria-label={`Colour for ${label}`} style={{ top: pos.top, left: pos.left, width: PANEL_W }}>
          <div className="swatches">
            {SERIES_LIGHT.map((c, i) => (
              <button key={c} type="button" aria-label={SWATCH_NAMES[i]} title={SWATCH_NAMES[i]} aria-pressed={picked === c}
                style={{ background: shown(c, dark) }} onClick={() => { onPick(c); setOpen(false); }} />
            ))}
          </div>
          <div className="color-pop-foot">
            <label className="custom">
              <input type="color" value={isHex(current) ? current : "#257de0"} onChange={(e) => onPick(e.target.value)} />
              Custom…
            </label>
            <button type="button" className="btn ghost small" disabled={!picked} onClick={() => { onPick(null); setOpen(false); }}>Reset</button>
          </div>
        </div>
      )}
    </>
  );
}
