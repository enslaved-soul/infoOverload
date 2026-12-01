import { afterEach, describe, expect, it, vi } from "vitest";
import { batchUrl, FetchTransport } from "../src/transport";
import type { EventPayload } from "../src/types";

const events = [{ event_id: "e1" }] as unknown as EventPayload[];
afterEach(() => vi.unstubAllGlobals());

const stubFetch = (impl: () => Promise<Partial<Response>>) => {
  const f = vi.fn((_url?: unknown, _init?: RequestInit) => impl());
  vi.stubGlobal("fetch", f);
  return f;
};

describe("FetchTransport", () => {
  it.each([
    [202, "ok"], [200, "ok"], [429, "retry"], [500, "retry"], [503, "retry"], [400, "drop"], [401, "drop"], [413, "drop"],
  ])("maps HTTP %i to %s", async (status, expected) => {
    stubFetch(async () => ({ ok: status < 400, status }));
    expect(await new FetchTransport("http://x").send(events)).toBe(expected);
  });

  it("retries on network errors", async () => {
    stubFetch(async () => { throw new TypeError("Network request failed"); });
    expect(await new FetchTransport("http://x").send(events)).toBe("retry");
  });

  it("sets keepalive only when a limit is configured and the body fits", async () => {
    const f = stubFetch(async () => ({ ok: true, status: 202 }));
    await new FetchTransport("http://x", { keepaliveLimitBytes: 1000 }).send(events);
    expect(f.mock.calls[0]![1]).toMatchObject({ keepalive: true });
    await new FetchTransport("http://x", { keepaliveLimitBytes: 5 }).send(events);
    expect(f.mock.calls[1]![1]).toMatchObject({ keepalive: false });
    await new FetchTransport("http://x").send(events); // React Native: option not applicable
    expect(f.mock.calls[2]![1]).not.toHaveProperty("keepalive");
  });

  it("builds the batch url with an encoded write key and no double slash", () => {
    expect(batchUrl("https://i.example.com//", "wk a/b")).toBe("https://i.example.com/v1/batch?write_key=wk%20a%2Fb");
  });
});
