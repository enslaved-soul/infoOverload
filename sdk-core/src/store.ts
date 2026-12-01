import type { EventPayload, Storage } from "./types";

/** Events per stored segment. Small enough that rewriting a partly-sent segment is cheap. */
const SEGMENT_SIZE = 100;

const idxKey = (prefix: string) => `${prefix}:idx`;
const segKey = (prefix: string, id: number) => `${prefix}:seg:${id}`;

/** Every storage key the queue may have written, for adapters that must preload storage (React Native). */
export function queueStorageKeys(prefix: string, read: (key: string) => string | null): string[] {
  const keys = [prefix, idxKey(prefix)];
  for (const id of parseIdx(read(idxKey(prefix)))) keys.push(segKey(prefix, id));
  return keys;
}

function parseIdx(raw: string | null): number[] {
  if (!raw) return [];
  try {
    const v = JSON.parse(raw);
    return Array.isArray(v) ? v.filter((n): n is number => Number.isInteger(n)) : [];
  } catch {
    return [];
  }
}

/**
 * Append-only persistence for the unsent queue.
 *
 * The queue used to be saved as one JSON blob, so every save re-serialised every event (O(n) per write,
 * O(n^2) while offline). Here each event is written once, in a small numbered segment, and an index
 * lists the segments. Saving costs O(new events); acknowledging sent events deletes whole segments.
 * Events that were persisted and then sent are removed; a crash in between just re-sends them, which the
 * server deduplicates by event_id.
 */
export class QueueStore {
  private segOf = new WeakMap<EventPayload, number>();
  private segSize = new Map<number, number>();
  private idx: number[] = [];
  private nextId = 1;

  constructor(
    private storage: Storage,
    private prefix: string,
  ) {}

  /** Reads everything persisted. Events from the legacy single-blob format come back unpersisted so the next save rewrites them as segments. */
  load(): EventPayload[] {
    const out: EventPayload[] = [];
    const ids = parseIdx(this.storage.getItem(idxKey(this.prefix)));
    const live: number[] = [];
    for (const id of ids) {
      const events = this.readSegment(id);
      if (events === null) {
        this.storage.removeItem(segKey(this.prefix, id)); // missing or corrupt
        continue;
      }
      live.push(id);
      this.segSize.set(id, events.length);
      for (const e of events) {
        this.segOf.set(e, id);
        out.push(e);
      }
      this.nextId = Math.max(this.nextId, id + 1);
    }
    this.idx = live;
    if (live.length !== ids.length) this.writeIdx();

    const legacy = this.storage.getItem(this.prefix);
    if (legacy) {
      this.storage.removeItem(this.prefix);
      try {
        const v = JSON.parse(legacy);
        if (Array.isArray(v)) out.unshift(...(v as EventPayload[]));
      } catch {
        // corrupted; ignore
      }
    }
    return out;
  }

  /** Writes events that aren't stored yet. Cheap to call repeatedly: already-stored events are skipped. */
  save(events: readonly EventPayload[]): void {
    const fresh = events.filter((e) => !this.segOf.has(e));
    if (fresh.length === 0) return;
    for (let i = 0; i < fresh.length; i += SEGMENT_SIZE) {
      const chunk = fresh.slice(i, i + SEGMENT_SIZE);
      const id = this.nextId++;
      this.storage.setItem(segKey(this.prefix, id), JSON.stringify(chunk));
      this.segSize.set(id, chunk.length);
      this.idx.push(id);
      for (const e of chunk) this.segOf.set(e, id);
    }
    this.writeIdx();
  }

  /** Forgets events that are no longer in the queue (sent, rejected, or dropped for size). `remaining` is what's still queued. */
  release(removed: readonly EventPayload[], remaining: readonly EventPayload[]): void {
    const touched = new Set<number>();
    for (const e of removed) {
      const id = this.segOf.get(e);
      if (id !== undefined) touched.add(id);
    }
    if (touched.size === 0) return;

    const left = new Map<number, EventPayload[]>();
    for (const e of remaining) {
      const id = this.segOf.get(e);
      if (id !== undefined && touched.has(id)) {
        const list = left.get(id);
        if (list) list.push(e);
        else left.set(id, [e]);
      }
    }

    let idxChanged = false;
    for (const id of touched) {
      const rest = left.get(id);
      if (!rest) {
        this.storage.removeItem(segKey(this.prefix, id));
        this.segSize.delete(id);
        this.idx = this.idx.filter((x) => x !== id);
        idxChanged = true;
      } else if (rest.length !== this.segSize.get(id)) {
        this.storage.setItem(segKey(this.prefix, id), JSON.stringify(rest));
        this.segSize.set(id, rest.length);
      }
    }
    if (idxChanged) this.writeIdx();
  }

  private readSegment(id: number): EventPayload[] | null {
    const raw = this.storage.getItem(segKey(this.prefix, id));
    if (!raw) return null;
    try {
      const v = JSON.parse(raw);
      return Array.isArray(v) ? (v as EventPayload[]) : null;
    } catch {
      return null;
    }
  }

  private writeIdx(): void {
    if (this.idx.length === 0) this.storage.removeItem(idxKey(this.prefix));
    else this.storage.setItem(idxKey(this.prefix), JSON.stringify(this.idx));
  }
}
