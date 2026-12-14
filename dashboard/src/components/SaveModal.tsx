import { useEffect, useState } from "react";
import { api } from "../api";
import type { Dashboard, DashboardItem } from "../types";

/** A card to add: a report, or text (an answer saved from Ask AI). */
export type NewCard = Omit<DashboardItem, "id">;

/**
 * Adds cards to a dashboard, an existing one or a new one. With a single card its title can be edited.
 * `preset` picks a dashboard by name (an AI's offer); a name that doesn't exist yet becomes the new dashboard's name.
 */
export function SaveModal({ project, cards, preset, onClose, onSaved }: {
  project: string; cards: NewCard[]; preset?: string; onClose: () => void; onSaved: (msg: string) => void;
}) {
  const [dashboards, setDashboards] = useState<Dashboard[] | null>(null);
  const [target, setTarget] = useState("");
  const [newName, setNewName] = useState(preset ?? "");
  const [title, setTitle] = useState(cards[0]?.title ?? "");
  const [err, setErr] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    api.dashboards(project).then((d) => {
      setDashboards(d);
      const match = preset ? d.find((x) => x.name.toLowerCase() === preset.toLowerCase()) : undefined;
      setTarget(match?.id ?? (preset ? "__new__" : d[0]?.id ?? "__new__"));
    }).catch((e: Error) => setErr(e.message));
  }, [project, preset]);

  const save = async () => {
    setBusy(true); setErr(null);
    try {
      const dash = target === "__new__" ? (newName.trim() ? await saveToNew(project, newName.trim()) : null) : dashboards?.find((d) => d.id === target);
      if (!dash) { setErr("Name the new dashboard"); setBusy(false); return; }
      const items = cards.map((c, i) => ({ ...c, id: crypto.randomUUID(), title: cards.length === 1 && i === 0 ? (title.trim() || c.title) : c.title }));
      await api.saveDashboard(dash.id, { items: [...(dash.items ?? []), ...items] });
      onSaved(`Saved ${cards.length === 1 ? "to" : `${cards.length} cards to`} “${dash.name}”`);
    } catch (e) { setErr((e as Error).message); setBusy(false); }
  };

  return (
    <div className="scrim" onClick={onClose}>
      <div className="modal" role="dialog" aria-label="Save to dashboard" onClick={(e) => e.stopPropagation()}>
        <h2 style={{ marginBottom: 14 }}>Save to dashboard</h2>
        {cards.length === 1 ? (
          <div className="field"><label htmlFor="save-title">Title</label><input id="save-title" value={title} onChange={(e) => setTitle(e.target.value)} /></div>
        ) : (
          <ul className="save-list">{cards.map((c, i) => <li key={i}>{c.text ? "Answer: " : "Chart: "}{c.title}</li>)}</ul>
        )}
        <div className="field">
          <label htmlFor="save-dash">Dashboard</label>
          <select id="save-dash" value={target} onChange={(e) => setTarget(e.target.value)} disabled={!dashboards}>
            {dashboards?.map((d) => <option key={d.id} value={d.id}>{d.name}</option>)}
            <option value="__new__">+ New dashboard…</option>
          </select>
        </div>
        {target === "__new__" && <div className="field"><label htmlFor="save-new">New dashboard name</label><input id="save-new" value={newName} onChange={(e) => setNewName(e.target.value)} autoFocus /></div>}
        {err && <p className="error small">{err}</p>}
        <div className="row" style={{ justifyContent: "flex-end" }}>
          <button className="btn" onClick={onClose}>Cancel</button>
          <button className="btn primary" onClick={save} disabled={busy || !dashboards || cards.length === 0}>Save</button>
        </div>
      </div>
    </div>
  );
}

const saveToNew = (project: string, name: string) => api.createDashboard(project, name);
