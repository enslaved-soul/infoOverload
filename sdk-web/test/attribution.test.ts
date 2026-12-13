import { afterEach, describe, expect, it, vi } from "vitest";
import { MemoryStorage, type EventPayload, type SendResult, type Transport } from "@infooverload/core";
import { firstTouch, landingTouch } from "../src/attribution";
import { Client } from "../src/client";

describe("landingTouch", () => {
  it("reads utm tags and the referring domain", () => {
    expect(landingTouch("https://shop.example/?utm_source=google&utm_medium=cpc&utm_campaign=xmas&x=1", "https://www.google.com/search?q=a"))
      .toEqual({ utm_source: "google", utm_medium: "cpc", utm_campaign: "xmas", referring_domain: "google.com" });
  });
  it("calls a visit with no referrer direct, and leaves out a referrer from the same site", () => {
    expect(landingTouch("https://shop.example/", "")).toEqual({ referring_domain: "direct" });
    expect(landingTouch("https://www.shop.example/a", "https://shop.example/b")).toEqual({});
  });
  it("keeps the first visit's source as initial_*", () => {
    expect(firstTouch({ utm_source: "news", utm_term: "x", referring_domain: "t.co" }))
      .toEqual({ initial_utm_source: "news", initial_referring_domain: "t.co" });
  });
});

class FakeTransport implements Transport {
  sent: EventPayload[] = [];
  async send(events: EventPayload[]): Promise<SendResult> {
    this.sent.push(...events);
    return "ok";
  }
}

describe("Client attribution", () => {
  afterEach(() => vi.unstubAllGlobals());

  const visit = (href: string, referrer: string) => {
    vi.stubGlobal("location", new URL(href));
    vi.stubGlobal("document", { referrer, title: "", visibilityState: "visible", addEventListener() {}, removeEventListener() {} });
  };

  it("adds the session's source to its events, and the first visit's to every later one", async () => {
    const storage = new MemoryStorage();
    const transport = new FakeTransport();
    visit("https://shop.example/?utm_source=newsletter&utm_campaign=dec", "https://mail.example.org/");
    const c = new Client({ writeKey: "k", endpoint: "http://x", batchSize: 100, sessionTimeout: 1000 }, { storage, transport });
    c.track("view", { path: "/a" });
    visit("https://shop.example/b", "https://shop.example/"); // a page later in the same session
    c.track("click", { utm_source: "mine" }); // the event's own value wins
    c.identify("u1", { plan: "pro" });
    await c.flush();
    c.shutdown();
    const [view, click, ident] = transport.sent;
    expect(view!.props).toEqual({ path: "/a", utm_source: "newsletter", utm_campaign: "dec", referring_domain: "mail.example.org",
      initial_utm_source: "newsletter", initial_utm_campaign: "dec", initial_referring_domain: "mail.example.org" });
    expect(click!.props.utm_source).toBe("mine");
    expect(click!.props.utm_campaign).toBe("dec");
    expect(ident!.props).toEqual({ plan: "pro" }); // person traits stay clean

    // A later session from search: new source, same first touch.
    const later = new FakeTransport();
    vi.useFakeTimers();
    vi.setSystemTime(Date.now() + 60_000);
    visit("https://shop.example/", "https://www.bing.com/");
    const c2 = new Client({ writeKey: "k", endpoint: "http://x", batchSize: 100, sessionTimeout: 1000 }, { storage, transport: later });
    c2.track("view");
    await c2.flush();
    c2.shutdown();
    vi.useRealTimers();
    expect(later.sent[0]!.props).toEqual({ referring_domain: "bing.com",
      initial_utm_source: "newsletter", initial_utm_campaign: "dec", initial_referring_domain: "mail.example.org" });
  });

  it("can be turned off", async () => {
    visit("https://shop.example/?utm_source=x", "");
    const transport = new FakeTransport();
    const c = new Client({ writeKey: "k", endpoint: "http://x", batchSize: 100, attribution: false }, { storage: new MemoryStorage(), transport });
    c.track("view");
    await c.flush();
    c.shutdown();
    expect(transport.sent[0]!.props).toEqual({});
  });
});
