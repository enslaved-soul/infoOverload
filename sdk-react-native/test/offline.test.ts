import { QueueStore, STORAGE_KEYS, type EventPayload } from "@infooverload/core";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { netInfoConnectivity } from "../src/connectivity";
import { createSDK } from "../src/sdk";
import { FakeAppState, FakeAsyncKV, FakeConnectivity, FakeTransport, IOS } from "./helpers";

class MapStorage {
  constructor(private m: Map<string, string>) {}
  getItem(k: string) { return this.m.get(k) ?? null; }
  setItem(k: string, v: string) { this.m.set(k, v); }
  removeItem(k: string) { this.m.delete(k); }
}
const persisted = (kv: FakeAsyncKV) => new QueueStore(new MapStorage(kv.data), STORAGE_KEYS.queue).load().map((e: EventPayload) => e.event_name);

const cfg = { writeKey: "wk", endpoint: "http://localhost:8082", batchSize: 1000, trackAppLifecycle: false };

function setup(kv = new FakeAsyncKV(), conn?: FakeConnectivity) {
  const appState = new FakeAppState();
  const transport = new FakeTransport();
  const sdk = createSDK({ Platform: IOS, AppState: appState, transport, defaultConnectivity: conn ? () => conn : undefined });
  return { sdk, appState, transport, kv, conn, config: { ...cfg, storage: kv } };
}

describe("React Native offline queue", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  it("stores events in AsyncStorage as soon as the device goes offline, without waiting for a background transition", async () => {
    const conn = new FakeConnectivity();
    const s = setup(undefined, conn);
    await s.sdk.init(s.config);
    conn.set(false);
    s.sdk.track("tapped_a");
    s.sdk.track("tapped_b");
    await vi.advanceTimersByTimeAsync(10);
    expect(persisted(s.kv)).toEqual(["tapped_a", "tapped_b"]);
    expect(s.transport.sent).toHaveLength(0);
  });

  it("sends everything, in order, the moment connectivity returns, and clears storage", async () => {
    const conn = new FakeConnectivity();
    const s = setup(undefined, conn);
    await s.sdk.init(s.config);
    conn.set(false);
    s.sdk.track("one");
    s.sdk.track("two");
    await vi.advanceTimersByTimeAsync(10);

    conn.set(true);
    await vi.advanceTimersByTimeAsync(10);
    expect(s.transport.sent.map((e) => e.event_name)).toEqual(["one", "two"]);
    expect(persisted(s.kv)).toEqual([]);
  });

  it("works without NetInfo: a failed send flips to offline, then the probe notices the network", async () => {
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);
    const s = setup(); // no connectivity module
    await s.sdk.init(s.config);
    s.transport.results = ["offline"];
    s.sdk.track("before_outage");
    await s.sdk.flush();
    await vi.advanceTimersByTimeAsync(10);
    expect(persisted(s.kv)).toEqual(["before_outage"]);

    fetchMock.mockResolvedValue({ ok: true, status: 200 }); // /healthz answers: network is back
    await vi.advanceTimersByTimeAsync(15_000);
    expect(s.transport.sent.map((e) => e.event_name)).toEqual(["before_outage"]);
    expect(String(fetchMock.mock.calls[0]![0])).toBe("http://localhost:8082/healthz");
    vi.unstubAllGlobals();
  });

  it("restores offline events after the app was killed, including the segment files, then delivers them", async () => {
    const conn = new FakeConnectivity();
    const first = setup(undefined, conn);
    await first.sdk.init(first.config);
    conn.set(false);
    for (let i = 0; i < 250; i++) first.sdk.track(`e${i}`); // spans several stored segments
    await vi.advanceTimersByTimeAsync(10);

    const second = setup(new FakeAsyncKV(new Map(first.kv.data))); // new process, same disk, now online
    await second.sdk.init(second.config);
    await vi.advanceTimersByTimeAsync(10);
    expect(second.transport.sent).toHaveLength(250);
    expect(second.transport.sent[0]!.event_name).toBe("e0");
    expect(second.transport.sent[249]!.event_name).toBe("e249");
  });

  it("checks for the network immediately when the app returns to the foreground", async () => {
    const fetchMock = vi.fn().mockRejectedValue(new Error("offline"));
    vi.stubGlobal("fetch", fetchMock);
    const s = setup();
    await s.sdk.init(s.config);
    s.transport.results = ["offline"];
    s.sdk.track("x");
    await s.sdk.flush();
    await vi.advanceTimersByTimeAsync(10);
    s.appState.emit("background");
    await vi.advanceTimersByTimeAsync(10);

    fetchMock.mockClear();
    fetchMock.mockResolvedValue({ ok: true, status: 200 });
    s.appState.emit("active"); // user is back with a connection; no waiting for the 10-60s probe timer
    await vi.advanceTimersByTimeAsync(10);
    expect(fetchMock).toHaveBeenCalled();
    expect(s.transport.sent.map((e) => e.event_name)).toContain("x");
    vi.unstubAllGlobals();
  });
});

describe("netInfoConnectivity", () => {
  const make = (initial: object) => {
    let listener: ((s: object) => void) | undefined;
    const ni = {
      addEventListener: (l: (s: object) => void) => { listener = l; l(initial); return () => { listener = undefined; }; },
      fetch: async () => initial,
    };
    return { conn: netInfoConnectivity(ni), emit: (s: object) => listener?.(s), ni };
  };

  it("treats an explicit false as offline and unknown (null) as online", () => {
    const seen: boolean[] = [];
    const { conn, emit } = make({ isConnected: true, isInternetReachable: null });
    conn.subscribe((o) => seen.push(o));
    emit({ isConnected: false, isInternetReachable: false });
    emit({ isConnected: true, isInternetReachable: false }); // wifi without internet
    emit({ isConnected: true, isInternetReachable: true });
    expect(seen).toEqual([true, false, false, true]);
    expect(conn.isOnline()).toBe(true);
  });

  it("unsubscribes cleanly", () => {
    const { conn, emit } = make({ isConnected: true });
    const seen: boolean[] = [];
    const off = conn.subscribe((o) => seen.push(o));
    off();
    emit({ isConnected: false });
    expect(seen).toEqual([true]);
  });
});
