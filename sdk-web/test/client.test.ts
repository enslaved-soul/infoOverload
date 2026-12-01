import { describe, expect, it } from "vitest";
import { Client } from "../src/client";
import { MemoryStorage } from "../src/storage";
import type { EventPayload, SendResult, Transport } from "../src/types";

class FakeTransport implements Transport {
  sent: EventPayload[] = [];
  async send(events: EventPayload[]): Promise<SendResult> {
    this.sent.push(...events);
    return "ok";
  }
}

function makeClient(storage = new MemoryStorage()) {
  const transport = new FakeTransport();
  const client = new Client(
    { writeKey: "dev", endpoint: "http://localhost:8082", batchSize: 100, appVersion: "1.2.3" },
    { storage, transport },
  );
  return { client, transport, storage };
}

describe("Client", () => {
  it("builds events in the ingestor's wire format", async () => {
    const { client, transport } = makeClient();
    client.track("signup", { plan: "pro" });
    await client.flush();
    client.shutdown();

    const ev = transport.sent[0]!;
    expect(ev.event_type).toBe("track");
    expect(ev.event_name).toBe("signup");
    expect(ev.props).toEqual({ plan: "pro" });
    expect(ev.event_id).toMatch(/^[0-9a-f-]{36}$/);
    expect(ev.anon_id).toBe(client.getAnonymousId());
    expect(ev.session_id).not.toBe("");
    expect(ev.context.platform).toBe("web");
    expect(ev.context.app_version).toBe("1.2.3");
    expect(new Date(ev.time_stamp).toISOString()).toBe(ev.time_stamp);
  });

  it("keeps the anonymous id across instances", () => {
    const storage = new MemoryStorage();
    const a = makeClient(storage).client;
    const b = makeClient(storage).client;
    expect(b.getAnonymousId()).toBe(a.getAnonymousId());
    a.shutdown();
    b.shutdown();
  });

  it("attaches the user id after identify and clears it on reset", async () => {
    const { client, transport } = makeClient();
    const anonBefore = client.getAnonymousId();
    client.identify("user-42", { email: "a@b.c" });
    client.track("purchase");
    client.reset();
    client.track("after_logout");
    await client.flush();
    client.shutdown();

    const [identify, purchase, afterLogout] = transport.sent;
    expect(identify!.event_type).toBe("identify");
    expect(identify!.props).toEqual({ email: "a@b.c" });
    expect(purchase!.user_id).toBe("user-42");
    expect(afterLogout!.user_id).toBe("");
    expect(afterLogout!.anon_id).not.toBe(anonBefore);
  });

  it("ignores events without a name", async () => {
    const { client, transport } = makeClient();
    client.track("");
    await client.flush();
    client.shutdown();
    expect(transport.sent).toHaveLength(0);
  });

  it("requires writeKey and endpoint", () => {
    expect(() => new Client({ writeKey: "", endpoint: "x" })).toThrow(/writeKey/);
    expect(() => new Client({ writeKey: "k", endpoint: "" })).toThrow(/endpoint/);
  });
});
