import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { EventQueue, MAX_EVENTS_PER_REQUEST } from "../src/queue";
import { MemoryStorage } from "../src/storage";
import type { EventPayload, SendResult, Transport } from "../src/types";

function makeEvent(i: number): EventPayload {
  return {
    event_id: `e${i}`,
    event_type: "track",
    event_name: "test",
    time_stamp: new Date(0).toISOString(),
    user_id: "",
    anon_id: "a",
    session_id: "s",
    context: { platform: "web", app_version: "", os_version: "", device_model: "" },
    props: {},
  };
}

class FakeTransport implements Transport {
  calls: EventPayload[][] = [];
  results: SendResult[] = [];
  async send(events: EventPayload[]): Promise<SendResult> {
    this.calls.push(events);
    return this.results.shift() ?? "ok";
  }
}

function makeQueue(transport: Transport, storage = new MemoryStorage(), overrides = {}) {
  return new EventQueue({
    transport,
    batchSize: 3,
    flushInterval: 1000,
    maxQueueSize: 10,
    storage,
    storageKey: "q",
    ...overrides,
  });
}

describe("EventQueue", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  it("sends once batchSize events are queued", async () => {
    const t = new FakeTransport();
    const q = makeQueue(t);
    q.enqueue(makeEvent(1));
    q.enqueue(makeEvent(2));
    expect(t.calls).toHaveLength(0);
    q.enqueue(makeEvent(3));
    await vi.advanceTimersByTimeAsync(0);
    expect(t.calls).toHaveLength(1);
    expect(t.calls[0]!.map((e) => e.event_id)).toEqual(["e1", "e2", "e3"]);
    expect(q.length).toBe(0);
  });

  it("sends on the flush interval below batchSize", async () => {
    const t = new FakeTransport();
    const q = makeQueue(t);
    q.start();
    q.enqueue(makeEvent(1));
    await vi.advanceTimersByTimeAsync(1000);
    expect(t.calls).toHaveLength(1);
    q.stop();
  });

  it("keeps events and backs off on retry, then succeeds", async () => {
    const t = new FakeTransport();
    t.results = ["retry"];
    const q = makeQueue(t);
    q.enqueue(makeEvent(1));
    await q.flush();
    expect(q.length).toBe(1);

    await q.flush();
    expect(t.calls).toHaveLength(1);

    vi.advanceTimersByTime(2001);
    await q.flush();
    expect(t.calls).toHaveLength(2);
    expect(q.length).toBe(0);
  });

  it("drops events the ingestor rejects", async () => {
    const t = new FakeTransport();
    t.results = ["drop"];
    const q = makeQueue(t);
    q.enqueue(makeEvent(1));
    await q.flush();
    expect(q.length).toBe(0);
  });

  it("drops the oldest events beyond maxQueueSize", () => {
    const t = new FakeTransport();
    const q = makeQueue(t, new MemoryStorage(), { batchSize: 100 });
    for (let i = 0; i < 12; i++) q.enqueue(makeEvent(i));
    expect(q.length).toBe(10);
    expect(q.takeUnsent()[0]!.event_id).toBe("e2");
  });

  it("caps a single request at the ingestor's batch limit", async () => {
    const t = new FakeTransport();
    const q = makeQueue(t, new MemoryStorage(), { batchSize: 10_000, maxQueueSize: 10_000 });
    for (let i = 0; i < MAX_EVENTS_PER_REQUEST + 5; i++) q.enqueue(makeEvent(i));
    await q.flush();
    expect(t.calls[0]).toHaveLength(MAX_EVENTS_PER_REQUEST);
    expect(q.length).toBe(5);
  });

  it("does not hand in-flight events to takeUnsent", async () => {
    let release!: (r: SendResult) => void;
    const t: Transport = { send: () => new Promise((r) => (release = r)) };
    const q = makeQueue(t, new MemoryStorage(), { batchSize: 100 });
    q.enqueue(makeEvent(1));
    const pending = q.flush();
    q.enqueue(makeEvent(2));
    expect(q.takeUnsent().map((e) => e.event_id)).toEqual(["e2"]);
    release("ok");
    await pending;
    expect(q.length).toBe(0);
  });

  it("persists restored events and reloads them in a new queue", () => {
    const storage = new MemoryStorage();
    const q = makeQueue(new FakeTransport(), storage);
    q.restore([makeEvent(1), makeEvent(2)]);
    const reloaded = makeQueue(new FakeTransport(), storage);
    expect(reloaded.length).toBe(2);
    expect(storage.getItem("q")).toBeNull();
  });
});
