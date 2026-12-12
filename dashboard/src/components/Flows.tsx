import { useEffect, useMemo, useRef, useState } from "react";
import type { FlowsResult } from "../types";
import { useColorFor, type ColorMap, type OnColor } from "../theme";
import { fmt, pct } from "./Charts";
import { ColorPick } from "./ColorPick";

const NODE_W = 10;
const GAP = 12;
const OTHER = "Other";

function useWidth<T extends HTMLElement>() {
  const ref = useRef<T>(null);
  const [w, setW] = useState(0);
  useEffect(() => {
    if (!ref.current) return;
    const ro = new ResizeObserver(([e]) => setW(Math.floor(e.contentRect.width)));
    ro.observe(ref.current);
    return () => ro.disconnect();
  }, []);
  return [ref, w] as const;
}

interface Placed { x: number; y: number; h: number; color: string }

/**
 * A flow (Sankey) diagram: one column per step, one bar per event sized by people, bands for who went where.
 * Colour follows the event name, so the same event has the same colour in every column.
 */
export function FlowChart({ data, compact, colors, onColor, within = "session" }: { data: FlowsResult; compact?: boolean; colors?: ColorMap; onColor?: OnColor; within?: "session" | "day" }) {
  const [ref, width] = useWidth<HTMLDivElement>();
  const [view, setView] = useState<"diagram" | "table">("diagram");
  const [hover, setHover] = useState<number | null>(null);
  const colorFor = useColorFor(colors);
  const before = data.direction === "before";

  // Event names by how many people they hold across steps, for stable palette slots.
  const names = useMemo(() => {
    const total = new Map<string, number>();
    data.nodes.forEach((n) => n.name !== OTHER && total.set(n.name, (total.get(n.name) ?? 0) + n.people));
    return [...total.entries()].sort((a, b) => b[1] - a[1]).map(([n]) => n);
  }, [data]);
  const colorOf = (name: string) => (name === OTHER ? "var(--text-3)" : colorFor(`flow:${name}`, Math.max(names.indexOf(name), 0)));

  const height = compact ? 260 : 380;
  const layout = useMemo(() => {
    if (!width || !data.nodes.length) return null;
    const cols = data.depth + 1;
    // Labels sit on one side of every node ("after": right, "before": left), with room kept at that edge.
    const labelRoom = Math.max(60, Math.min(150, width / cols - NODE_W - 8));
    const usable = width - NODE_W - labelRoom;
    // Columns run left to right in time order: for "before", the anchor is on the right.
    const colX = (step: number) => {
      const c = before ? data.depth - step : step;
      return (before ? labelRoom : 0) + (usable * c) / Math.max(cols - 1, 1);
    };
    const byStep: number[][] = Array.from({ length: cols }, () => []);
    data.nodes.forEach((n, i) => byStep[n.step]?.push(i));
    const scale = Math.min(...byStep.map((ids) => {
      const sum = ids.reduce((a, i) => a + data.nodes[i].people, 0);
      return sum ? (height - (ids.length - 1) * GAP) / sum : Infinity;
    }));
    const placed: Placed[] = [];
    byStep.forEach((ids) => {
      let y = 0;
      ids.forEach((i) => {
        const h = Math.max(data.nodes[i].people * scale, 2);
        placed[i] = { x: colX(data.nodes[i].step), y, h, color: colorOf(data.nodes[i].name) };
        y += h + GAP;
      });
    });
    // Bands: stacked at each end in the order of the node at the other end, so they don't cross needlessly.
    const outOff = new Map<number, number>(), inOff = new Map<number, number>();
    const links = [...data.links].map((l, k) => ({ ...l, k }));
    const bySrc = [...links].sort((a, b) => a.source - b.source || placed[a.target].y - placed[b.target].y);
    const byDst = [...links].sort((a, b) => a.target - b.target || placed[a.source].y - placed[b.source].y);
    const y0 = new Map<number, number>(), y1 = new Map<number, number>();
    bySrc.forEach((l) => { const o = outOff.get(l.source) ?? 0; y0.set(l.k, placed[l.source].y + o); outOff.set(l.source, o + l.people * scale); });
    byDst.forEach((l) => { const o = inOff.get(l.target) ?? 0; y1.set(l.k, placed[l.target].y + o); inOff.set(l.target, o + l.people * scale); });
    const bands = links.map((l) => {
      const s = placed[l.source], t = placed[l.target];
      const th = Math.max(l.people * scale, 1);
      // Bands always go left to right on screen.
      const [ax, ay, bx, by] = s.x < t.x ? [s.x + NODE_W, y0.get(l.k)!, t.x, y1.get(l.k)!] : [t.x + NODE_W, y1.get(l.k)!, s.x, y0.get(l.k)!];
      const mx = (ax + bx) / 2;
      const d = `M${ax},${ay} C${mx},${ay} ${mx},${by} ${bx},${by} L${bx},${by + th} C${mx},${by + th} ${mx},${ay + th} ${ax},${ay + th} Z`;
      return { d, l, color: placed[before ? l.source : l.target].color };
    });
    return { placed, bands, labelRight: () => !before };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [width, data, height, before, colors]);

  if (data.people === 0) return <div className="empty">No one did {data.event} in this range.</div>;

  return (
    <div>
      {!compact && (
        <div className="toolbar">
          <span className="muted small">
            {fmt(data.people)} people did <b>{data.event}</b>. What they did {before ? "just before" : "next"}, {within === "day" ? "within 24 hours" : "in the same session"}.
          </span>
          <span className="grow" />
          <div className="seg" role="group" aria-label="View">
            <button aria-pressed={view === "diagram"} onClick={() => setView("diagram")}>Diagram</button>
            <button aria-pressed={view === "table"} onClick={() => setView("table")}>Table</button>
          </div>
        </div>
      )}
      {view === "table" ? <FlowTable data={data} /> : (
        <div ref={ref} className="flow" style={{ height }}>
          {layout && (
            <svg width={width} height={height} role="img" aria-label={`Flows ${before ? "before" : "after"} ${data.event}`}>
              {layout.bands.map((b, i) => (
                <path key={i} d={b.d} fill={b.color} className="band" opacity={hover === null ? 0.28 : hover === b.l.source || hover === b.l.target ? 0.55 : 0.1}>
                  <title>{`${data.nodes[b.l.source].name} → ${data.nodes[b.l.target].name}: ${fmt(b.l.people)} people (${pct(b.l.people / data.people)} of all)`}</title>
                </path>
              ))}
              {data.nodes.map((n, i) => {
                const p = layout.placed[i];
                const right = layout.labelRight();
                const tx = right ? p.x + NODE_W + 6 : p.x - 6;
                const mid = p.y + p.h / 2;
                return (
                  <g key={i} onMouseEnter={() => setHover(i)} onMouseLeave={() => setHover(null)}>
                    <rect x={p.x} y={p.y} width={NODE_W} height={p.h} rx={2} fill={p.color} />
                    <title>{`${n.name}: ${fmt(n.people)} people (${pct(n.people / data.people)})${n.exits ? ` · ${fmt(n.exits)} did nothing more` : ""}`}</title>
                    {p.h >= 9 && (
                      <text x={tx} y={p.h >= 26 ? mid - 3 : mid + 4} textAnchor={right ? "start" : "end"} className="flow-label">
                        {n.name}
                        {p.h < 26 && <tspan className="flow-num"> {fmt(n.people)}</tspan>}
                      </text>
                    )}
                    {p.h >= 26 && (
                      <text x={tx} y={mid + 11} textAnchor={right ? "start" : "end"} className="flow-num">
                        {fmt(n.people)} · {pct(n.people / data.people, 0)}{n.exits ? ` · ${fmt(n.exits)} stop` : ""}
                      </text>
                    )}
                  </g>
                );
              })}
            </svg>
          )}
        </div>
      )}
      {view === "diagram" && (
        <ul className="legend">
          {names.slice(0, 10).map((n) => (
            <li key={n}>
              {onColor ? <ColorPick label={n} value={colors?.[`flow:${n}`]} current={colorOf(n)} onPick={(c) => onColor(`flow:${n}`, c)} /> : <i style={{ background: colorOf(n) }} />}
              {n}
            </li>
          ))}
          {data.nodes.some((n) => n.name === OTHER) && <li><i style={{ background: "var(--text-3)" }} />Other (less common events)</li>}
        </ul>
      )}
    </div>
  );
}

/** The same numbers as a table: each step's events with people, share of everyone, and how many stopped there. */
function FlowTable({ data }: { data: FlowsResult }) {
  return (
    <div className="scroll-x">
      <table className="data">
        <thead><tr><th>Step</th><th>Event</th><th>People</th><th>Share</th><th>Did nothing more</th></tr></thead>
        <tbody>
          {data.nodes.map((n, i) => (
            <tr key={i}>
              <td>{n.step === 0 ? "start" : `${data.direction === "before" ? "−" : "+"}${n.step}`}</td>
              <td style={{ textAlign: "left" }}>{n.name}</td>
              <td>{fmt(n.people)}</td>
              <td>{pct(n.people / data.people)}</td>
              <td>{n.exits ? fmt(n.exits) : "–"}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
