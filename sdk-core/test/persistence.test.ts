import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { EventQueue } from "../src/queue";
import { MemoryStorage } from "../src/storage";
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

const make = (t: Transport, storage: MemoryStorage) =>
  new EventQueue({ transport: t, batchSize: 10_000, flushInterval: 1000, maxQueueSize: 1000, storage, storageKey: "q" });

describe("persisted queue stays accurate after a partial flush", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  it("keeps unsent events in storage instead of dropping the whole stored copy", async () => {
    const storage = new MemoryStorage();
    const q = make(new T(), storage);
    q.enqueue(ev(1));
    q.persist(); // e.g. the app went to the background
    q.enqueue(ev(2)); // arrives while backgrounded, not yet persisted
    await q.flush(); // sends [e1, e2] successfully, queue is now empty
    expect(storage.getItem("q")).toBeNull();

    // Same, but only part of the queue goes out (MAX_EVENTS_PER_REQUEST = 500).
    for (let i = 0; i < 600; i++) q.enqueue(ev(i));
    q.persist();
    await q.flush(); // first 500 sent
    const stored = JSON.parse(storage.getItem("q")!) as EventPayload[];
    expect(stored).toHaveLength(100); // the remainder survives a crash, the sent ones don't get resent
  });

  it("does not write storage on flush when nothing was ever persisted", async () => {
    const storage = new MemoryStorage();
    const setItem = vi.spyOn(storage, "setItem");
    const q = make(new T(), storage);
    q.enqueue(ev(1));
    await q.flush();
    expect(setItem).not.toHaveBeenCalled();
  });

  it("resetBackoff lets a flush run right after a failure", async () => {
    const t = new T();
    t.results = ["retry"];
    const q = make(t, new MemoryStorage());
    q.enqueue(ev(1));
    await q.flush(); // fails, backs off
    await q.flush();
    expect(q.length).toBe(1); // still in backoff
    q.resetBackoff();
    await q.flush();
    expect(q.length).toBe(0);
  });
});
