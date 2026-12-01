import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { EventQueue } from "../src/queue";
import { MemoryStorage } from "../src/storage";
import { QueueStore } from "../src/store";
import { SessionManager } from "../src/session";
import type { Connectivity, EventPayload, SendResult, Transport } from "../src/types";

const ev = (i: number): EventPayload => ({
  event_id: `e${i}`, event_type: "track", event_name: "t", time_stamp: new Date(0).toISOString(),
  user_id: "", anon_id: "a", session_id: "s",
  context: { platform: "web", app_version: "", os_version: "", device_model: "" }, props: {},
});

class FakeTransport implements Transport {
  calls: EventPayload[][] = [];
  results: SendResult[] = [];
  async send(events: EventPayload[]): Promise<SendResult> {
    const r = this.results.shift() ?? "ok";
    this.calls.push(events);
    return r;
  }
  get delivered() { return this.calls.flat().map((e) => e.event_id); }
}

class FakeConnectivity implements Connectivity {
  online: boolean | undefined = true;
  listeners = new Set<(o: boolean) => void>();
  isOnline() { return this.online; }
  subscribe(l: (o: boolean) => void) { this.listeners.add(l); return () => this.listeners.delete(l); }
  set(o: boolean) { this.online = o; [...this.listeners].forEach((l) => l(o)); }
}

class CountingStorage extends MemoryStorage {
  writes = 0;
  setItem(k: string, v: string) { this.writes++; super.setItem(k, v); }
}

const stored = (s: MemoryStorage) => new QueueStore(s, "q").load().map((e) => e.event_id);

function make(o: { t?: FakeTransport; storage?: MemoryStorage; probe?: () => Promise<boolean>; conn?: Connectivity; batchSize?: number } = {}) {
  const t = o.t ?? new FakeTransport();
  const storage = o.storage ?? new MemoryStorage();
  const q = new EventQueue({
    transport: t, batchSize: o.batchSize ?? 5, flushInterval: 5000, maxQueueSize: 1000, storage, storageKey: "q",
    probe: o.probe, connectivity: o.conn, probeIntervalMs: 10_000,
  });
  q.start();
  return { q, t, storage };
}

describe("going offline", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  it("stores events right away after a send finds no network, and stops sending", async () => {
    const t = new FakeTransport();
    t.results = ["offline"];
    const { q, storage } = make({ t, probe: async () => false });
    for (let i = 1; i <= 5; i++) q.enqueue(ev(i)); // reaches batchSize, send fails
    await vi.advanceTimersByTimeAsync(0);
    expect(q.isOffline).toBe(true);
    expect(stored(storage)).toEqual(["e1", "e2", "e3", "e4", "e5"]);

    // new events while offline are stored on the next tick, and nothing is sent
    q.enqueue(ev(6));
    q.enqueue(ev(7));
    await vi.advanceTimersByTimeAsync(0);
    expect(stored(storage)).toHaveLength(7);
    await vi.advanceTimersByTimeAsync(4000);
    expect(t.calls).toHaveLength(1); // no hammering the dead network every flush interval
    q.stop();
  });

  it("probes on a backoff schedule and flushes in order as soon as the probe succeeds", async () => {
    const t = new FakeTransport();
    t.results = ["offline"];
    let reachable = false;
    const probe = vi.fn(async () => reachable);
    const { q, storage } = make({ t, probe });
    for (let i = 1; i <= 5; i++) q.enqueue(ev(i));
    await vi.advanceTimersByTimeAsync(0);

    await vi.advanceTimersByTimeAsync(13_000); // first probe (~8-12s)
    expect(probe).toHaveBeenCalledTimes(1);
    expect(q.isOffline).toBe(true);

    // gaps grow: 1.5x per miss, so the second probe is not due within another 8s
    await vi.advanceTimersByTimeAsync(8_000);
    expect(probe).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(10_000);
    expect(probe).toHaveBeenCalledTimes(2);

    reachable = true;
    await vi.advanceTimersByTimeAsync(25_000);
    expect(q.isOffline).toBe(false);
    expect(t.calls).toHaveLength(2); // the failed attempt, then the real send
    expect(t.calls[1]!.map((e) => e.event_id)).toEqual(["e1", "e2", "e3", "e4", "e5"]);
    expect(q.length).toBe(0);
    expect(stored(storage)).toEqual([]); // storage is cleaned up once delivered
    q.stop();
  });

  it("caps probe spacing at one minute", async () => {
    const t = new FakeTransport();
    t.results = ["offline"];
    const probe = vi.fn(async () => false);
    const { q } = make({ t, probe });
    for (let i = 1; i <= 5; i++) q.enqueue(ev(i));
    await vi.advanceTimersByTimeAsync(0);
    await vi.advanceTimersByTimeAsync(10 * 60_000);
    // 10 minutes: probes at ~10s, 15s, 22s, 34s, 50s, then ~60s apart, so about 14. A flat 10s schedule would be 60.
    expect(probe.mock.calls.length).toBeGreaterThan(8);
    expect(probe.mock.calls.length).toBeLessThan(18);
    q.stop();
  });

  it("goes offline from the device signal without a failed send, and resumes the moment it's back", async () => {
    const conn = new FakeConnectivity();
    const { q, t, storage } = make({ conn, probe: async () => false });
    conn.set(false);
    expect(q.isOffline).toBe(true);
    for (let i = 1; i <= 7; i++) q.enqueue(ev(i));
    await vi.advanceTimersByTimeAsync(0);
    expect(t.calls).toHaveLength(0); // never tried the network
    expect(stored(storage)).toHaveLength(7);

    conn.set(true);
    await vi.advanceTimersByTimeAsync(0);
    expect(q.isOffline).toBe(false);
    expect(t.delivered).toEqual(["e1", "e2", "e3", "e4", "e5", "e6", "e7"]);
    expect(stored(storage)).toEqual([]);
    q.stop();
  });

  it("starts offline when the device already reports no network", async () => {
    const conn = new FakeConnectivity();
    conn.online = false;
    const { q, t } = make({ conn, probe: async () => false });
    expect(q.isOffline).toBe(true);
    q.enqueue(ev(1));
    await vi.advanceTimersByTimeAsync(10_000);
    expect(t.calls).toHaveLength(0);
    q.stop();
  });

  it("goes back offline if the device claimed to be online but the send still fails (captive portal)", async () => {
    const conn = new FakeConnectivity();
    const t = new FakeTransport();
    const { q } = make({ conn, t, probe: async () => false });
    conn.set(false);
    q.enqueue(ev(1));
    t.results = ["offline"];
    conn.set(true);
    await vi.advanceTimersByTimeAsync(0);
    expect(t.calls).toHaveLength(1);
    expect(q.isOffline).toBe(true);
    q.stop();
  });

  it("recovers events after the app is killed while offline", async () => {
    const storage = new MemoryStorage();
    const t1 = new FakeTransport();
    t1.results = ["offline"];
    const a = make({ t: t1, storage, probe: async () => false, batchSize: 2 });
    a.q.enqueue(ev(1));
    a.q.enqueue(ev(2));
    await vi.advanceTimersByTimeAsync(0);
    a.q.enqueue(ev(3));
    await vi.advanceTimersByTimeAsync(0);
    a.q.stop(); // "killed": no shutdown persist

    const b = make({ storage });
    await vi.advanceTimersByTimeAsync(0);
    expect(b.t.delivered).toEqual(["e1", "e2", "e3"]);
    expect(stored(storage)).toEqual([]);
    b.q.stop();
  });

  it("an explicit flush() while offline checks for the network right away", async () => {
    const t = new FakeTransport();
    t.results = ["offline"];
    let reachable = false;
    const { q } = make({ t, probe: async () => reachable });
    for (let i = 1; i <= 5; i++) q.enqueue(ev(i));
    await vi.advanceTimersByTimeAsync(0);
    reachable = true;
    await q.flush();
    await vi.advanceTimersByTimeAsync(0);
    expect(q.isOffline).toBe(false);
    expect(t.calls).toHaveLength(2);
    q.stop();
  });

  it("stops all timers on stop()", async () => {
    const t = new FakeTransport();
    t.results = ["offline"];
    const probe = vi.fn(async () => false);
    const { q } = make({ t, probe });
    for (let i = 1; i <= 5; i++) q.enqueue(ev(i));
    await vi.advanceTimersByTimeAsync(0);
    q.stop();
    await vi.advanceTimersByTimeAsync(5 * 60_000);
    expect(probe).not.toHaveBeenCalled();
  });
});

describe("staying fast", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  it("writes nothing to storage while online, however many events are tracked", () => {
    const storage = new CountingStorage();
    const { q } = make({ storage, batchSize: 10_000 });
    for (let i = 0; i < 500; i++) q.enqueue(ev(i));
    expect(storage.writes).toBe(0);
    q.stop();
  });

  it("stores a burst of 1000 offline events in ~10 small writes, not 1000 full rewrites", async () => {
    const storage = new CountingStorage();
    const t = new FakeTransport();
    t.results = ["offline"];
    const { q } = make({ storage, t, probe: async () => false, batchSize: 1 });
    q.enqueue(ev(0));
    await vi.advanceTimersByTimeAsync(0);
    storage.writes = 0;
    for (let i = 1; i <= 1000; i++) q.enqueue(ev(i));
    await vi.advanceTimersByTimeAsync(0);
    expect(storage.writes).toBeLessThanOrEqual(12); // 1000 events / 100 per segment + the index
    expect(stored(storage)).toHaveLength(1000); // capped at maxQueueSize; the oldest event was evicted
    expect(stored(storage)[0]).toBe("e1");
    q.stop();
  });

  it("each later offline event costs only its own write (no re-serialising the backlog)", async () => {
    const storage = new CountingStorage();
    const t = new FakeTransport();
    t.results = ["offline"];
    const { q } = make({ storage, t, probe: async () => false, batchSize: 1 });
    q.enqueue(ev(0));
    await vi.advanceTimersByTimeAsync(0);
    for (let i = 1; i <= 500; i++) q.enqueue(ev(i));
    await vi.advanceTimersByTimeAsync(0);
    const bytes: number[] = [];
    const orig = storage.setItem.bind(storage);
    storage.setItem = (k, v) => { bytes.push(v.length); orig(k, v); };
    q.enqueue(ev(9999));
    await vi.advanceTimersByTimeAsync(0);
    expect(Math.max(...bytes)).toBeLessThan(1000); // one event plus the small index, not 500 events
    q.stop();
  });

  it("session tracking does not write storage on every event", () => {
    const storage = new CountingStorage();
    const s = new SessionManager(storage, "s", 30 * 60_000);
    for (let i = 0; i < 1000; i++) s.touch(1_000_000 + i * 5); // 5 seconds of rapid events
    expect(storage.writes).toBe(1);
    s.touch(1_000_000 + 16_000); // 15s later the activity time is refreshed once
    expect(storage.writes).toBe(2);
  });
});
