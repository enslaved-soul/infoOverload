import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { EventQueue } from "../src/queue";
import { MemoryStorage } from "../src/storage";
import { QueueStore } from "../src/store";
import type { EventPayload, SendResult, Transport } from "../src/types";

const ev = (i: number): EventPayload => ({
  event_id: `e${i}`, event_type: "track", event_name: "t", time_stamp: new Date(0).toISOString(),
  user_id: "", anon_id: "a", session_id: "s",
  context: { platform: "ios", app_version: "", os_version: "", device_model: "" }, props: {},
});

class T implements Transport {
  results: SendResult[] = [];
  async send(): Promise<SendResult> { return this.results.shift() ?? "ok"; }
}

const make = (t: Transport, storage: MemoryStorage, o: object = {}) =>
  new EventQueue({ transport: t, batchSize: 10_000, flushInterval: 1000, maxQueueSize: 1000, storage, storageKey: "q", ...o });
const stored = (storage: MemoryStorage) => new QueueStore(storage, "q").load().map((e) => e.event_id);

describe("stored queue stays accurate", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  it("keeps unsent events in storage after a partial flush and drops the sent ones", async () => {
    const storage = new MemoryStorage();
    const q = make(new T(), storage);
    for (let i = 0; i < 600; i++) q.enqueue(ev(i));
    q.persist(); // e.g. the app went to the background
    await q.flush(); // MAX_EVENTS_PER_REQUEST = 500 go out
    const left = stored(storage);
    expect(left).toHaveLength(100);
    expect(left[0]).toBe("e500"); // a crash now would resend nothing that was already delivered
  });

  it("removes everything from storage once the queue is fully sent", async () => {
    const storage = new MemoryStorage();
    const q = make(new T(), storage);
    q.enqueue(ev(1));
    q.persist();
    await q.flush();
    expect(stored(storage)).toEqual([]);
    expect(storage.getItem("q:idx")).toBeNull();
  });

  it("does not touch storage on flush when nothing was ever persisted", async () => {
    const storage = new MemoryStorage();
    const setItem = vi.spyOn(storage, "setItem");
    const q = make(new T(), storage);
    q.enqueue(ev(1));
    await q.flush();
    expect(setItem).not.toHaveBeenCalled();
  });

  it("persists immediately when the server asks us to back off", async () => {
    const storage = new MemoryStorage();
    const t = new T();
    t.results = ["retry"];
    const q = make(t, storage);
    q.enqueue(ev(1));
    await q.flush();
    expect(stored(storage)).toEqual(["e1"]);
  });

  it("releases stored copies of events dropped for queue size", () => {
    const storage = new MemoryStorage();
    const q = make(new T(), storage, { maxQueueSize: 3 });
    for (let i = 0; i < 3; i++) q.enqueue(ev(i));
    q.persist();
    q.enqueue(ev(3)); // evicts e0
    q.persist();
    expect(stored(storage)).toEqual(["e1", "e2", "e3"]);
  });

  it("trims an oversized stored queue on load", () => {
    const storage = new MemoryStorage();
    const a = make(new T(), storage, { maxQueueSize: 10 });
    for (let i = 0; i < 10; i++) a.enqueue(ev(i));
    a.persist();
    const b = make(new T(), storage, { maxQueueSize: 4 });
    expect(b.length).toBe(4);
    expect(stored(storage)).toEqual(["e6", "e7", "e8", "e9"]);
  });

  it("migrates the old single-blob format", () => {
    const storage = new MemoryStorage();
    storage.setItem("q", JSON.stringify([ev(1), ev(2)]));
    const q = make(new T(), storage);
    expect(q.length).toBe(2);
    expect(storage.getItem("q")).toBeNull();
    q.persist();
    expect(stored(storage)).toEqual(["e1", "e2"]);
  });

  it("ignores missing or corrupt segments", () => {
    const storage = new MemoryStorage();
    const a = make(new T(), storage);
    a.enqueue(ev(1));
    a.persist();
    storage.setItem("q:seg:1", "{not json");
    storage.setItem("q:idx", JSON.stringify([1, 7]));
    const b = make(new T(), storage);
    expect(b.length).toBe(0);
    expect(storage.getItem("q:seg:1")).toBeNull();
  });

  it("resetBackoff lets a flush run right after a failure", async () => {
    const t = new T();
    t.results = ["retry"];
    const q = make(t, new MemoryStorage());
    q.enqueue(ev(1));
    await q.flush();
    await q.flush();
    expect(q.length).toBe(1);
    q.resetBackoff();
    await q.flush();
    expect(q.length).toBe(0);
  });
});
