import { describe, expect, it } from "vitest";
import { BaseClient, MemoryStorage, STORAGE_KEYS, type EventPayload, type SendResult, type Transport } from "../src";

class Capture implements Transport {
  sent: EventPayload[] = [];
  async send(events: EventPayload[]): Promise<SendResult> {
    this.sent.push(...events);
    return "ok";
  }
}

const context = { platform: "web", app_version: "1", os_version: "x", device_model: "y" };
const make = (storage = new MemoryStorage()) => {
  const transport = new Capture();
  const client = new BaseClient({ writeKey: "wk", endpoint: "http://localhost" }, { storage, context, transport, probe: async () => true });
  return { client, transport, storage };
};

describe("groups", () => {
  it("sends a group event with traits and tags later events with every group", async () => {
    const { client, transport } = make();
    client.track("before");
    client.group("company", "acme", { name: "Acme", plan: "pro" });
    client.group("team", "growth");
    client.track("after", { a: 1 });
    await client.flush();
    client.shutdown();
    const [before, company, team, after] = transport.sent as [EventPayload, EventPayload, EventPayload, EventPayload];
    expect(before.groups).toBeUndefined();
    expect(company).toMatchObject({ event_type: "group", event_name: "$group", props: { name: "Acme", plan: "pro" }, groups: { company: "acme" } });
    expect(team.groups).toEqual({ team: "growth" }); // a group event carries only its own group
    expect(after.groups).toEqual({ company: "acme", team: "growth" });
  });

  it("ignores bad types and empty keys, caps at five types, and keeps groups across restarts", async () => {
    const { client, transport, storage } = make();
    client.group("Company", "x");
    client.group("company", "");
    for (const t of ["a", "b", "c", "d", "e", "f"]) client.group(t, t + "1");
    expect(Object.keys(client.getGroups())).toEqual(["a", "b", "c", "d", "e"]);
    client.group("a", "a2"); // a new key for an existing type replaces it
    expect(client.getGroups().a).toBe("a2");
    client.shutdown();
    expect(JSON.parse(storage.getItem(STORAGE_KEYS.groups)!)).toMatchObject({ a: "a2" });
    const again = make(storage);
    expect(again.client.getGroups()).toEqual({ a: "a2", b: "b1", c: "c1", d: "d1", e: "e1" });
    again.client.shutdown();
    expect(transport.sent.filter((e) => e.event_type === "group")).toHaveLength(0); // nothing sent yet: no flush
  });

  it("removeGroup and reset stop tagging events", async () => {
    const { client, transport } = make();
    client.group("company", "acme");
    client.group("team", "growth");
    client.removeGroup("team");
    client.track("one");
    client.reset();
    client.track("two");
    await client.flush();
    client.shutdown();
    const named = (n: string) => transport.sent.find((e) => e.event_name === n)!;
    expect(named("one").groups).toEqual({ company: "acme" });
    expect(named("two").groups).toBeUndefined();
  });
});
