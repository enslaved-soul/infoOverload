import { STORAGE_KEYS, type EventPayload } from "@infooverload/core";
import { describe, expect, it } from "vitest";
import type { LinkingLike } from "../src/deeplink";
import { parseDeepLink } from "../src/deeplink";
import { createSDK } from "../src/sdk";
import { FakeAppState, FakeAsyncKV, FakeTransport, flushMicrotasks, IOS } from "./helpers";

class FakeLinking implements LinkingLike {
  listeners = new Set<(e: { url: string }) => void>();
  constructor(private initial: string | null = null, private hang = false) {}
  getInitialURL() { return this.hang ? new Promise<string | null>(() => {}) : Promise.resolve(this.initial); }
  addEventListener(_t: "url", l: (e: { url: string }) => void) { this.listeners.add(l); return { remove: () => this.listeners.delete(l) }; }
  open(url: string) { [...this.listeners].forEach((l) => l({ url })); }
}

const cfg = { writeKey: "wk_test", endpoint: "http://localhost:8082", batchSize: 1000 };
function setup(linking: FakeLinking, kv = new FakeAsyncKV(), opts: Record<string, unknown> = {}) {
  const appState = new FakeAppState();
  const transport = new FakeTransport();
  const sdk = createSDK({ Platform: IOS, AppState: appState, Linking: linking, transport });
  return { sdk, appState, transport, config: { ...cfg, storage: kv, ...opts } };
}
const byName = (evs: EventPayload[], n: string) => evs.filter((e) => e.event_name === n);

describe("parseDeepLink", () => {
  it("keeps utm tags and chosen parameters, and drops the rest of the query", () => {
    expect(parseDeepLink("myapp://product/42?utm_source=newsletter&utm_campaign=spring%20sale&token=secret&ref=abc#frag", ["ref"])).toEqual({
      link: "myapp://product/42",
      params: { utm_source: "newsletter", utm_campaign: "spring sale", ref: "abc" },
    });
  });

  it("handles universal links, credentials, plus signs, bad encoding and empty values", () => {
    expect(parseDeepLink("https://user:pw@example.com/p?utm_source=a+b&utm_medium=&utm_term=%E0%A4%A&x")).toEqual({
      link: "https://example.com/p",
      params: { utm_source: "a b", utm_term: "%E0%A4%A" },
    });
    expect(parseDeepLink("myapp://home")).toEqual({ link: "myapp://home", params: {} });
    expect(parseDeepLink("?utm_source=google-play&utm_medium=organic")?.params).toEqual({ utm_source: "google-play", utm_medium: "organic" });
    expect(parseDeepLink("")).toBeNull();
    expect(parseDeepLink(undefined as unknown as string)).toBeNull();
  });
});

describe("deep links", () => {
  it("credits a launch from a link to its source, from app_opened on", async () => {
    const { sdk, transport, config } = setup(new FakeLinking("myapp://offer/9?utm_source=email&utm_campaign=winback&code=XYZ"));
    await sdk.init(config);
    sdk.track("purchase");
    await sdk.flush();

    expect(transport.sent.map((e) => e.event_name)).toEqual(["app_opened", "deep_link_opened", "purchase"]);
    const src = { utm_source: "email", utm_campaign: "winback", initial_utm_source: "email", initial_utm_campaign: "winback" };
    expect(transport.sent[0]!.props).toEqual({ ...src, from_background: false });
    expect(transport.sent[1]!.props).toEqual({ ...src, deep_link: "myapp://offer/9", cold_start: true });
    expect(transport.sent[2]!.props).toEqual(src);
    expect(JSON.stringify(transport.sent)).not.toContain("XYZ");
  });

  it("records links that arrive while the app runs; a later session keeps only the first source", async () => {
    const linking = new FakeLinking(null);
    const { sdk, transport, config } = setup(linking, undefined, { sessionTimeout: 1000 });
    const c = await sdk.init(config);
    linking.open("https://example.com/promo?utm_source=twitter");
    sdk.track("viewed");
    await sdk.flush();
    // Still the device's first session, so the link is also its first source.
    const src = { utm_source: "twitter", initial_utm_source: "twitter" };
    expect(byName(transport.sent, "app_opened")[0]!.props).toEqual({ from_background: false });
    expect(byName(transport.sent, "deep_link_opened")[0]!.props).toEqual({ ...src, deep_link: "https://example.com/promo", cold_start: false });
    expect(byName(transport.sent, "viewed")[0]!.props).toEqual(src);

    // A new session (after the timeout) has no source until a link brings one.
    await new Promise((r) => setTimeout(r, 1100));
    sdk.track("later");
    await sdk.flush();
    expect(byName(transport.sent, "later")[0]!.props).toEqual({ initial_utm_source: "twitter" });
    linking.open("myapp://x?utm_source=push");
    sdk.track("again");
    await sdk.flush();
    expect(byName(transport.sent, "again")[0]!.props).toEqual({ utm_source: "push", initial_utm_source: "twitter" });
    c.shutdown();
    expect(linking.listeners.size).toBe(0);
  });

  it("lets a deferred link reported early in the first session set the first source", async () => {
    const { sdk, transport, config } = setup(new FakeLinking(null), undefined, { trackAppLifecycle: false });
    await sdk.init(config);
    sdk.track("first");
    sdk.trackDeepLink("?utm_source=google-play&utm_medium=cpc", { provider: "install_referrer" });
    sdk.track("second");
    await sdk.flush();
    expect(byName(transport.sent, "first")[0]!.props).toEqual({});
    expect(byName(transport.sent, "deep_link_opened")[0]!.props).toMatchObject({ provider: "install_referrer", utm_medium: "cpc" });
    expect(byName(transport.sent, "second")[0]!.props).toEqual({
      utm_source: "google-play", utm_medium: "cpc", initial_utm_source: "google-play", initial_utm_medium: "cpc",
    });
  });

  it("keeps the first source across restarts, and gives devices installed before attribution none", async () => {
    const kv = new FakeAsyncKV();
    const a = setup(new FakeLinking("myapp://x?utm_source=ads"), kv, { trackAppLifecycle: false });
    (await a.sdk.init(a.config)).shutdown();
    for (let i = 0; i < 20; i++) await flushMicrotasks(); // let the writes reach storage, as they do before any real restart
    const b = setup(new FakeLinking(null), kv, { trackAppLifecycle: false, sessionTimeout: 0 });
    await b.sdk.init(b.config);
    b.sdk.track("back");
    await b.sdk.flush();
    expect(byName(b.transport.sent, "back")[0]!.props).toEqual({ initial_utm_source: "ads" });

    // An existing install (identity saved, no attribution yet): a link later doesn't become its "first" source.
    const old = new FakeAsyncKV(new Map([[STORAGE_KEYS.anonId, "anon-old"]]));
    const c = setup(new FakeLinking("myapp://x?utm_source=ads"), old, { trackAppLifecycle: false });
    await c.sdk.init(c.config);
    c.sdk.track("e");
    await c.sdk.flush();
    expect(byName(c.transport.sent, "e")[0]!.props).toEqual({ utm_source: "ads" });
  });

  it("can be turned off, and doesn't wait long for a launch link that never comes", async () => {
    const off = setup(new FakeLinking("myapp://x?utm_source=ads"), undefined, { trackDeepLinks: false, attribution: false });
    await off.sdk.init(off.config);
    off.sdk.track("e");
    await off.sdk.flush();
    expect(off.transport.sent.map((e) => e.event_name)).toEqual(["app_opened", "e"]);
    expect(off.transport.sent[1]!.props).toEqual({});

    const slow = setup(new FakeLinking(null, true));
    const t0 = Date.now();
    await slow.sdk.init(slow.config);
    expect(Date.now() - t0).toBeLessThan(2500);
  });
});
