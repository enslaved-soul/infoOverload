import { describe, expect, it } from "vitest";
import { BaseClient } from "../src/client";
import { MemoryStorage } from "../src/storage";
import type { EventPayload, SendResult, Transport } from "../src/types";

class Capture implements Transport {
  sent: EventPayload[] = [];
  async send(events: EventPayload[]): Promise<SendResult> { this.sent.push(...events); return "ok"; }
}

const make = () => {
  const t = new Capture();
  const c = new BaseClient({ writeKey: "wk", endpoint: "http://x" }, {
    storage: new MemoryStorage(), transport: t, probe: async () => true,
    context: { platform: "web", app_version: "", os_version: "", device_model: "" },
  });
  return { c, t };
};

describe("person properties", () => {
  it("identify sends the traits the app chose, as an identify event for that user", async () => {
    const { c, t } = make();
    c.identify("customer-981", { plan: "pro", company: "Acme", seats: 12 });
    await c.flush();
    c.shutdown();
    expect(t.sent).toHaveLength(1);
    expect(t.sent[0]).toMatchObject({ event_type: "identify", user_id: "customer-981", props: { plan: "pro", company: "Acme", seats: 12 } });
  });

  it("setUserProperties updates the current person without changing who they are", async () => {
    const { c, t } = make();
    c.identify("u1");
    c.setUserProperties({ plan: "team" });
    c.setUserProperties({}); // nothing to set: ignored
    await c.flush();
    c.shutdown();
    expect(t.sent.map((e) => [e.event_type, e.user_id, e.props])).toEqual([
      ["identify", "u1", {}],
      ["identify", "u1", { plan: "team" }],
    ]);
  });

  it("before identify, properties belong to the anonymous visitor", async () => {
    const { c, t } = make();
    c.setUserProperties({ referrer: "newsletter" });
    await c.flush();
    c.shutdown();
    expect(t.sent[0]).toMatchObject({ event_type: "identify", user_id: "", anon_id: c.getAnonymousId() });
  });
});
