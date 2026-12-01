import { MemoryStorage, QueueStore, STORAGE_KEYS, type EventPayload, type SendResult, type Transport } from "@infooverload/core";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { Client } from "../src/client";
import { browserConnectivity } from "../src/connectivity";

class FakeTransport implements Transport {
  sent: EventPayload[] = [];
  async send(events: EventPayload[]): Promise<SendResult> { this.sent.push(...events); return "ok"; }
}

/** Minimal browser: window/document event targets plus navigator with onLine and sendBeacon. */
function stubBrowser(onLine: boolean, beaconOk = true) {
  const win = new EventTarget();
  const doc = Object.assign(new EventTarget(), { visibilityState: "visible", referrer: "", title: "" });
  const nav = { onLine, userAgent: "", sendBeacon: vi.fn(() => beaconOk) };
  vi.stubGlobal("window", win);
  vi.stubGlobal("document", doc);
  vi.stubGlobal("navigator", nav);
  vi.stubGlobal("Blob", class { constructor(public parts: unknown[]) {} });
  const hide = () => { doc.visibilityState = "hidden"; doc.dispatchEvent(new Event("visibilitychange")); };
  const setOnline = (v: boolean) => { nav.onLine = v; win.dispatchEvent(new Event(v ? "online" : "offline")); };
  return { nav, hide, setOnline };
}

const storedNames = (s: MemoryStorage) => new QueueStore(s, STORAGE_KEYS.queue).load().map((e) => e.event_name);
const cfg = { writeKey: "wk", endpoint: "http://localhost:8082", batchSize: 1000 };

describe("web SDK offline behaviour", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => { vi.useRealTimers(); vi.unstubAllGlobals(); });

  it("browserConnectivity follows the online/offline events and stops listening when unsubscribed", () => {
    const b = stubBrowser(true);
    const c = browserConnectivity()!;
    const seen: boolean[] = [];
    const off = c.subscribe((o) => seen.push(o));
    b.setOnline(false);
    b.setOnline(true);
    off();
    b.setOnline(false);
    expect(seen).toEqual([false, true]);
    expect(c.isOnline()).toBe(false);
  });

  it("stores events as soon as the browser goes offline and sends them when it comes back", async () => {
    const b = stubBrowser(true);
    const storage = new MemoryStorage();
    const transport = new FakeTransport();
    const client = new Client(cfg, { storage, transport });

    b.setOnline(false);
    client.track("clicked");
    client.track("scrolled");
    await vi.advanceTimersByTimeAsync(10);
    expect(storedNames(storage)).toEqual(["clicked", "scrolled"]);
    expect(transport.sent).toHaveLength(0);

    b.setOnline(true);
    await vi.advanceTimersByTimeAsync(10);
    expect(transport.sent.map((e) => e.event_name)).toEqual(["clicked", "scrolled"]);
    expect(storedNames(storage)).toEqual([]);
    client.shutdown();
  });

  it("does not use sendBeacon when the page is hidden offline (the browser would accept it, then lose it)", async () => {
    const b = stubBrowser(false);
    const storage = new MemoryStorage();
    const client = new Client(cfg, { storage, transport: new FakeTransport() });
    client.track("last_click");
    b.hide();
    expect(b.nav.sendBeacon).not.toHaveBeenCalled();
    expect(storedNames(storage)).toEqual(["last_click"]); // kept for the next visit
    client.shutdown();
  });

  it("sends with sendBeacon when hidden online, and keeps nothing stored", () => {
    const b = stubBrowser(true);
    const storage = new MemoryStorage();
    const client = new Client(cfg, { storage, transport: new FakeTransport() });
    client.track("bye");
    b.hide();
    expect(b.nav.sendBeacon).toHaveBeenCalledTimes(1);
    expect(storedNames(storage)).toEqual([]);
    client.shutdown();
  });

  it("keeps events stored when the browser refuses the beacon", () => {
    const b = stubBrowser(true, false);
    const storage = new MemoryStorage();
    const client = new Client(cfg, { storage, transport: new FakeTransport() });
    client.track("bye");
    b.hide();
    expect(storedNames(storage)).toEqual(["bye"]);
    client.shutdown();
  });
});
