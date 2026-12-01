import { QueueStore, STORAGE_KEYS, type EventPayload } from "@infooverload/core";
import { describe, expect, it, vi } from "vitest";
import { createSDK } from "../src/sdk";
import { FakeAppState, FakeAsyncKV, FakeTransport, IOS, flushMicrotasks } from "./helpers";

/** Sync view over the fake AsyncStorage contents, so tests can read what the SDK persisted. */
class MapStorage {
  constructor(private m: Map<string, string>) {}
  getItem(k: string) { return this.m.get(k) ?? null; }
  setItem(k: string, v: string) { this.m.set(k, v); }
  removeItem(k: string) { this.m.delete(k); }
}

const cfg = { writeKey: "wk_test", endpoint: "http://localhost:8082", batchSize: 1000, appVersion: "3.1.0" };

function setup(kv = new FakeAsyncKV(), opts: { trackAppLifecycle?: boolean } = {}) {
  const appState = new FakeAppState();
  const transport = new FakeTransport();
  const sdk = createSDK({ Platform: IOS, AppState: appState, transport });
  return { sdk, appState, transport, kv, config: { ...cfg, storage: kv, ...opts } };
}
const names = (evs: EventPayload[]) => evs.map((e) => e.event_name);

describe("React Native SDK", () => {
  it("emits app_opened on launch and sends events with mobile context", async () => {
    const { sdk, transport, config } = setup();
    await sdk.init(config);
    sdk.track("purchase", { amount: 5 });
    await sdk.flush();

    expect(names(transport.sent)).toEqual(["app_opened", "purchase"]);
    const [opened, purchase] = transport.sent;
    expect(opened!.props).toEqual({ from_background: false });
    expect(purchase!.context).toEqual({ platform: "ios", app_version: "3.1.0", os_version: "iOS 17.4", device_model: "iPhone" });
    expect(purchase!.props).toEqual({ amount: 5 });
  });

  it("records screens as screen_view with a screen_name property", async () => {
    const { sdk, transport, config } = setup(undefined, { trackAppLifecycle: false });
    await sdk.init(config);
    sdk.screen("Checkout", { items: 3 });
    sdk.screen("");
    await sdk.flush();
    expect(transport.sent).toHaveLength(1);
    expect(transport.sent[0]).toMatchObject({ event_type: "screen", event_name: "screen_view", props: { screen_name: "Checkout", items: 3 } });
  });

  it("buffers calls made before init finishes and replays them in order", async () => {
    const { sdk, transport, config } = setup(undefined, { trackAppLifecycle: false });
    const ready = sdk.init(config); // deliberately not awaited
    sdk.track("first");
    sdk.identify("user-1");
    sdk.track("second");
    await ready;
    await sdk.flush();
    expect(names(transport.sent)).toEqual(["first", "identify", "second"]);
    expect(transport.sent[2]!.user_id).toBe("user-1");
  });

  it("persists the queue when backgrounded, so a kill before the send doesn't lose events", async () => {
    const { sdk, appState, transport, kv, config } = setup(undefined, { trackAppLifecycle: false });
    await sdk.init(config);
    transport.results = ["retry"]; // offline when the app goes to the background
    sdk.track("last_action");
    appState.emit("background");
    await flushMicrotasks();

    const stored = new QueueStore(new MapStorage(kv.data), STORAGE_KEYS.queue).load();
    expect(names(stored)).toEqual(["last_action"]);
    expect(transport.sent).toHaveLength(0);
  });

  it("restores identity and unsent events after a restart, then sends them", async () => {
    const first = setup(undefined, { trackAppLifecycle: false });
    await first.sdk.init(first.config);
    first.sdk.identify("user-7");
    first.transport.results = ["retry", "retry"];
    first.sdk.track("before_kill");
    first.appState.emit("background");
    await flushMicrotasks();

    // New process, same AsyncStorage contents.
    const second = setup(new FakeAsyncKV(new Map(first.kv.data)), { trackAppLifecycle: false });
    await second.sdk.init(second.config);
    await second.sdk.flush();
    expect(names(second.transport.sent)).toEqual(["identify", "before_kill"]);
    expect(second.transport.sent[1]!.user_id).toBe("user-7");
    expect(second.transport.sent[1]!.anon_id).toBe(first.kv.data.get(STORAGE_KEYS.anonId)); // same device identity
  });

  it("tracks background/foreground transitions and retries immediately after coming back online", async () => {
    const { sdk, appState, transport, config } = setup();
    await sdk.init(config);
    await sdk.flush();
    transport.sent.length = 0;

    transport.results = ["retry"]; // background send fails (offline) and starts a backoff
    appState.emit("inactive"); // transient: saves and sends, but no event
    await flushMicrotasks();
    appState.emit("background");
    await flushMicrotasks();
    appState.emit("active"); // user is back; must not wait out the backoff
    await flushMicrotasks();
    await flushMicrotasks();

    expect(names(transport.sent)).toContain("app_backgrounded");
    const opened = transport.sent.filter((e) => e.event_name === "app_opened");
    expect(opened).toHaveLength(1);
    expect(opened[0]!.props).toEqual({ from_background: true });
  });

  it("ignores repeated init() and stops listening on shutdown", async () => {
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    const { sdk, appState, config } = setup();
    const a = await sdk.init(config);
    const b = await sdk.init(config);
    expect(b).toBe(a);
    expect(warn).toHaveBeenCalled();
    expect(appState.listenerCount).toBe(1);
    a.shutdown();
    expect(appState.listenerCount).toBe(0);
    warn.mockRestore();
  });

  it("surfaces bad config from init() and allows a corrected retry", async () => {
    const { sdk, config } = setup();
    await expect(sdk.init({ ...config, writeKey: "" })).rejects.toThrow(/writeKey/);
    await expect(sdk.init(config)).resolves.toBeDefined();
  });
});
