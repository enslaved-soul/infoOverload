import { afterEach, describe, expect, it, vi } from "vitest";
import { InfoOverload, MAX_BATCH_BYTES, type EventPayload, type FetchLike, type InfoOverloadOptions } from "../src";

interface Call {
  url: string;
  headers: Record<string, string>;
  body: string;
  events: EventPayload[];
}

type Reply = { status: number; headers?: Record<string, string>; body?: string } | Error;

/** Records requests; `reply` decides the response for the nth call (1-based). Default 202. */
function fakeFetch(reply: (n: number) => Reply = () => ({ status: 202 })) {
  const calls: Call[] = [];
  const fetch: FetchLike = async (url, init) => {
    calls.push({ url, headers: init.headers, body: init.body, events: JSON.parse(init.body) });
    const r = reply(calls.length);
    if (r instanceof Error) throw r;
    return { status: r.status, headers: new Headers(r.headers ?? {}), text: async () => r.body ?? "" };
  };
  return { fetch, calls };
}

function setup(opts: Partial<InfoOverloadOptions> = {}, reply?: (n: number) => Reply) {
  const { fetch, calls } = fakeFetch(reply);
  const warnings: string[] = [];
  const delays: number[] = [];
  const client = new InfoOverload({
    writeKey: "wk_test",
    endpoint: "http://ingest.test/",
    flushOnExit: false,
    fetch,
    logger: { debug: () => {}, warn: (...a) => warnings.push(a.map(String).join(" ")) },
    sleep: async (ms) => {
      delays.push(ms);
    },
    ...opts,
  });
  clients.push(client);
  const events = () => calls.flatMap((c) => c.events);
  return { client, calls, warnings, delays, events };
}

const clients: InfoOverload[] = [];
afterEach(async () => {
  vi.useRealTimers();
  await Promise.all(clients.splice(0).map((c) => c.shutdown()));
});

const tick = () => new Promise((r) => setImmediate(r));

describe("wire format", () => {
  it("sends track events with server context to /v1/batch with the write key header", async () => {
    const { client, calls } = setup({ appVersion: "2.4.0" });
    client.track({ userId: "u1", event: "payment_succeeded", properties: { amount: 49, plan: "pro" } });
    await client.flush();

    expect(calls).toHaveLength(1);
    const call = calls[0]!;
    expect(call.url).toBe("http://ingest.test/v1/batch");
    expect(call.headers["X-Write-Key"]).toBe("wk_test");
    expect(call.headers["Content-Type"]).toBe("application/json");
    const ev = call.events[0]!;
    expect(ev).toMatchObject({
      event_type: "track",
      event_name: "payment_succeeded",
      user_id: "u1",
      anon_id: "",
      session_id: "",
      props: { amount: 49, plan: "pro" },
      context: { platform: "node", app_version: "2.4.0", device_model: "server" },
    });
    expect(ev.context.os_version).toBe(`Node ${process.versions.node} ${process.platform}`);
    expect(ev.event_id).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[0-9a-f]{4}-[0-9a-f]{12}$/);
    expect(ev).not.toHaveProperty("project_id");
  });

  it("defaults properties to {} and app_version to empty", async () => {
    const { client, events } = setup();
    client.track({ anonymousId: "a1", event: "cron_ran" });
    await client.flush();
    expect(events()[0]).toMatchObject({ props: {}, anon_id: "a1", user_id: "", context: { app_version: "" } });
  });

  it("identify sends person properties, null clears, and both ids link the anonymous id", async () => {
    const { client, events } = setup();
    client.identify({ userId: "u1", anonymousId: "anon-9", traits: { plan: "team", trial: null } });
    client.identify({ userId: "u2" });
    await client.flush();
    expect(events()[0]).toMatchObject({
      event_type: "identify",
      event_name: "identify",
      user_id: "u1",
      anon_id: "anon-9",
      props: { plan: "team", trial: null },
    });
    expect(events()[1]).toMatchObject({ event_type: "identify", user_id: "u2", props: {} });
  });

  it("uses the given eventId so retries from the app are idempotent", async () => {
    const { client, events } = setup();
    client.track({ userId: "u1", event: "order_paid", eventId: "order-123-paid" });
    await client.flush();
    expect(events()[0]!.event_id).toBe("order-123-paid");
  });

  it("snapshots properties at track time", async () => {
    const { client, events } = setup();
    const props = { n: 1 };
    client.track({ userId: "u1", event: "e", properties: props });
    props.n = 2;
    await client.flush();
    expect(events()[0]!.props).toEqual({ n: 1 });
  });
});

describe("groups", () => {
  it("group() sends a $group event with one group and its traits; track() carries groups", async () => {
    const { client, events } = setup();
    client.group({ userId: "u1", groupType: "company", groupKey: "acme", traits: { name: "Acme Inc", plan: "pro" } });
    client.track({ userId: "u1", event: "report_exported", groups: { company: "acme", workspace: "ws_81" } });
    client.track({ userId: "u1", event: "no_groups" });
    await client.flush();
    const [g, t, n] = events();
    expect(g).toMatchObject({ event_type: "group", event_name: "$group", user_id: "u1", groups: { company: "acme" }, props: { name: "Acme Inc", plan: "pro" } });
    expect(t).toMatchObject({ event_type: "track", groups: { company: "acme", workspace: "ws_81" } });
    expect(n).not.toHaveProperty("groups");
  });

  it("refuses invalid groups instead of sending wrong ones", async () => {
    const { client, events, warnings } = setup();
    client.group({ userId: "u1", groupType: "Company", groupKey: "acme" });
    client.group({ userId: "u1", groupType: "company", groupKey: "" });
    client.group({ userId: "u1", groupType: "company", groupKey: "é".repeat(101) }); // 202 bytes
    client.track({ userId: "u1", event: "e", groups: { a: "1", b: "2", c: "3", d: "4", e: "5", f: "6" } });
    client.track({ userId: "u1", event: "e", groups: { company: 7 as unknown as string } });
    client.group({ groupType: "company", groupKey: "acme" }); // no person
    await client.flush();
    expect(events()).toHaveLength(0);
    expect(warnings).toHaveLength(6);
    client.group({ userId: "u1", groupType: "company", groupKey: "é".repeat(100) }); // exactly 200 bytes
    await client.flush();
    expect(events()).toHaveLength(1);
  });
});

describe("timestamps", () => {
  it("accepts a Date, an ISO string with an offset, and epoch ms, all sent as UTC ISO", async () => {
    const { client, events } = setup();
    client.track({ userId: "u", event: "a", timestamp: new Date("2026-11-20T10:00:00Z") });
    client.track({ userId: "u", event: "b", timestamp: "2026-11-20T12:30:00+02:00" });
    client.track({ userId: "u", event: "c", timestamp: Date.UTC(2026, 10, 20, 8) });
    await client.flush();
    expect(events().map((e) => e.time_stamp)).toEqual([
      "2026-11-20T10:00:00.000Z",
      "2026-11-20T10:30:00.000Z",
      "2026-11-20T08:00:00.000Z",
    ]);
  });

  it("defaults to now", async () => {
    const { client, events } = setup();
    const before = Date.now();
    client.track({ userId: "u", event: "a" });
    await client.flush();
    const ts = Date.parse(events()[0]!.time_stamp);
    expect(ts).toBeGreaterThanOrEqual(before);
    expect(ts).toBeLessThanOrEqual(Date.now());
  });
});

describe("validation", () => {
  it("logs and ignores bad input without throwing", async () => {
    const { client, calls, warnings } = setup();
    const circular: Record<string, unknown> = {};
    circular.self = circular;
    const bad: unknown[] = [
      undefined,
      { event: "no_ids" },
      { userId: "", anonymousId: "  ", event: "blank_ids" },
      { userId: "u", event: "" },
      { userId: "u" },
      { userId: "u", event: "x", properties: [1, 2] },
      { userId: "u", event: "x", properties: "nope" },
      { userId: "u", event: "x", timestamp: "not a date" },
      { userId: "u", event: "x", eventId: "x".repeat(129) },
      { userId: { id: 1 }, event: "x" },
      { userId: "u", event: "x", properties: circular },
      { userId: "u", event: "x", properties: { big: 10n } },
    ];
    for (const p of bad) expect(() => client.track(p as never)).not.toThrow();
    expect(() => client.identify({ userId: "", traits: { a: 1 } })).not.toThrow();
    expect(() => client.identify(undefined as never)).not.toThrow();
    await client.flush();
    expect(calls).toHaveLength(0);
    expect(warnings).toHaveLength(bad.length + 2);
  });

  it("accepts numeric ids as strings", async () => {
    const { client, events } = setup();
    client.track({ userId: 42 as unknown as string, event: "x" });
    await client.flush();
    expect(events()[0]!.user_id).toBe("42");
  });

  it("requires writeKey and endpoint", () => {
    expect(() => new InfoOverload({ writeKey: "", endpoint: "http://x" })).toThrow(/writeKey/);
    expect(() => new InfoOverload({ writeKey: "wk", endpoint: "" })).toThrow(/endpoint/);
  });
});

describe("batching", () => {
  it("sends automatically once flushAt events are queued", async () => {
    const { client, calls } = setup({ flushAt: 10 });
    for (let i = 0; i < 9; i++) client.track({ userId: "u", event: `e${i}` });
    await tick();
    expect(calls).toHaveLength(0);
    client.track({ userId: "u", event: "e9" });
    await tick();
    expect(calls).toHaveLength(1);
    expect(calls[0]!.events).toHaveLength(10);
  });

  it("splits by the server's 500-event limit", async () => {
    const { client, calls } = setup({ flushAt: 500 });
    for (let i = 0; i < 1100; i++) client.track({ userId: "u", event: "e", properties: { i } });
    await client.flush();
    expect(calls.map((c) => c.events.length)).toEqual([500, 500, 100]);
    expect(calls.flatMap((c) => c.events.map((e) => e.props.i))).toEqual([...Array(1100).keys()]);
  });

  it("splits by the 1 MiB body limit, measured in bytes", async () => {
    const { client, calls } = setup();
    // Multi-byte characters: 150k "é" is 300 kB of UTF-8 but only 150k JS chars, so counting chars would
    // wrongly fit all five events (750k chars) into one request.
    const blob = "é".repeat(150_000);
    for (let i = 0; i < 5; i++) client.track({ userId: "u", event: "big", properties: { blob, i } });
    await client.flush();
    expect(calls.map((c) => c.events.length)).toEqual([3, 2]);
    for (const c of calls) expect(Buffer.byteLength(c.body)).toBeLessThanOrEqual(MAX_BATCH_BYTES);
  });

  it("drops a single event over the limit and keeps the rest", async () => {
    const { client, events, warnings } = setup();
    client.track({ userId: "u", event: "huge", properties: { blob: "x".repeat(MAX_BATCH_BYTES) } });
    client.track({ userId: "u", event: "ok" });
    await client.flush();
    expect(events().map((e) => e.event_name)).toEqual(["ok"]);
    expect(warnings.join("\n")).toMatch(/over the 1 MiB request limit/);
  });

  it("drops the oldest events when the queue is full and warns once", async () => {
    const { client, events, warnings } = setup({ maxQueueSize: 3, flushAt: 100 });
    for (let i = 0; i < 6; i++) client.track({ userId: "u", event: `e${i}` });
    await client.flush();
    expect(events().map((e) => e.event_name)).toEqual(["e3", "e4", "e5"]);
    expect(warnings.filter((w) => /queue full/.test(w))).toHaveLength(1);
  });

  it("sends on the flush interval", async () => {
    vi.useFakeTimers();
    const { client, calls } = setup({ flushInterval: 5000 });
    client.track({ userId: "u", event: "e" });
    await vi.advanceTimersByTimeAsync(4999);
    expect(calls).toHaveLength(0);
    await vi.advanceTimersByTimeAsync(1);
    expect(calls).toHaveLength(1);
  });
});

describe("retries", () => {
  it("retries 5xx with exponential backoff and resends the same events", async () => {
    const { client, calls, delays } = setup({}, (n) => (n <= 2 ? { status: 503 } : { status: 202 }));
    client.track({ userId: "u", event: "e" });
    await client.flush();
    expect(calls).toHaveLength(3);
    expect(calls[2]!.body).toBe(calls[0]!.body);
    expect(delays).toHaveLength(2);
    expect(delays[0]).toBeGreaterThanOrEqual(500);
    expect(delays[0]).toBeLessThanOrEqual(1000);
    expect(delays[1]).toBeGreaterThanOrEqual(1000);
    expect(delays[1]).toBeLessThanOrEqual(2000);
  });

  it("retries 429 and honors Retry-After", async () => {
    const { client, calls, delays } = setup({}, (n) =>
      n === 1 ? { status: 429, headers: { "Retry-After": "3" } } : { status: 202 },
    );
    client.track({ userId: "u", event: "e" });
    await client.flush();
    expect(calls).toHaveLength(2);
    expect(delays).toEqual([3000]);
  });

  it("retries network errors", async () => {
    const { client, calls } = setup({}, (n) => (n === 1 ? new TypeError("fetch failed") : { status: 202 }));
    client.track({ userId: "u", event: "e" });
    await client.flush();
    expect(calls).toHaveLength(2);
  });

  it("retries a request that times out", async () => {
    let n = 0;
    const fetch: FetchLike = (_url, init) => {
      n++;
      if (n === 1) {
        return new Promise((_resolve, reject) => init.signal.addEventListener("abort", () => reject(new Error("aborted"))));
      }
      return Promise.resolve({ status: 202, headers: new Headers(), text: async () => "" });
    };
    const { client } = setup({ fetch, timeout: 20 });
    client.track({ userId: "u", event: "e" });
    await client.flush();
    expect(n).toBe(2);
  });

  it("gives up after maxRetries and logs", async () => {
    const { client, calls, delays, warnings } = setup({ maxRetries: 3 }, () => ({ status: 500 }));
    client.track({ userId: "u", event: "e" });
    await client.flush();
    expect(calls).toHaveLength(4);
    delays.forEach((d, i) => {
      expect(d).toBeGreaterThanOrEqual(1000 * 2 ** i * 0.5);
      expect(d).toBeLessThanOrEqual(1000 * 2 ** i);
    });
    expect(warnings.join("\n")).toMatch(/giving up on 1 events after 4 attempts \(HTTP 500/);
  });

  it("drops a batch the server rejects with 400 and keeps going", async () => {
    const { client, calls, delays, warnings } = setup({}, (n) =>
      n === 1 ? { status: 400, body: "event 0: event_name is required" } : { status: 202 },
    );
    client.track({ userId: "u", event: "a" });
    await client.flush();
    expect(calls).toHaveLength(1);
    expect(delays).toHaveLength(0);
    expect(warnings.join("\n")).toMatch(/rejected 1 events \(HTTP 400: event 0: event_name is required\)/);

    client.track({ userId: "u", event: "b" });
    await client.flush();
    expect(calls).toHaveLength(2);
  });

  it("warns about events the server dropped as too old", async () => {
    const { client, warnings } = setup({}, () => ({ status: 202, headers: { "X-Events-Dropped": "2" } }));
    client.track({ userId: "u", event: "old", timestamp: "2020-01-01T00:00:00Z" });
    await client.flush();
    expect(warnings.join("\n")).toMatch(/server dropped 2 of 1 events/);
  });
});

describe("flush and shutdown", () => {
  it("concurrent flushes don't send an event twice, and events added mid-send go out next", async () => {
    let release!: () => void;
    const gate = new Promise<void>((r) => (release = r));
    const calls: EventPayload[][] = [];
    const fetch: FetchLike = async (_url, init) => {
      calls.push(JSON.parse(init.body));
      if (calls.length === 1) await gate;
      return { status: 202, headers: new Headers(), text: async () => "" };
    };
    const { client } = setup({ fetch });
    client.track({ userId: "u", event: "a" });
    const f1 = client.flush();
    await tick();
    client.track({ userId: "u", event: "b" });
    const f2 = client.flush();
    const f3 = client.flush();
    expect(f3).toBe(f2);
    release();
    await Promise.all([f1, f2, f3]);
    expect(calls.map((b) => b.map((e) => e.event_name))).toEqual([["a"], ["b"]]);
  });

  it("flush with nothing queued sends nothing", async () => {
    const { client, calls } = setup();
    await client.flush();
    expect(calls).toHaveLength(0);
  });

  it("shutdown flushes, then ignores later calls", async () => {
    const { client, calls, warnings } = setup();
    client.track({ userId: "u", event: "a" });
    await client.shutdown();
    expect(calls).toHaveLength(1);
    client.track({ userId: "u", event: "late" });
    await client.flush();
    expect(calls).toHaveLength(1);
    expect(warnings.join("\n")).toMatch(/after shutdown/);
  });

  it("registers a beforeExit hook by default and removes it on shutdown", async () => {
    const before = process.listenerCount("beforeExit");
    const { client } = setup({ flushOnExit: true });
    expect(process.listenerCount("beforeExit")).toBe(before + 1);
    await client.shutdown();
    expect(process.listenerCount("beforeExit")).toBe(before);
    setup({ flushOnExit: false });
    expect(process.listenerCount("beforeExit")).toBe(before);
  });

  it("the beforeExit hook flushes queued events", async () => {
    const { client, calls } = setup({ flushOnExit: true });
    client.track({ userId: "u", event: "a" });
    process.emit("beforeExit", 0);
    await client.flush();
    expect(calls).toHaveLength(1);
  });
});
