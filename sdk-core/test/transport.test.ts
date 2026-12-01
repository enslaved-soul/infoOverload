import { afterEach, describe, expect, it, vi } from "vitest";
import { batchUrl, FetchTransport, httpProbe } from "../src/transport";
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

  it("reports no response at all (network down, DNS, server unreachable) as offline", async () => {
    stubFetch(async () => { throw new TypeError("Network request failed"); });
    expect(await new FetchTransport("http://x").send(events)).toBe("offline");
  });

  describe("httpProbe", () => {
    it("is reachable on any HTTP response, even an error status", async () => {
      stubFetch(async () => ({ ok: false, status: 503 }));
      expect(await httpProbe("http://x/")()).toBe(true);
    });

    it("is unreachable when fetch rejects, and calls <endpoint>/healthz", async () => {
      const f = stubFetch(async () => { throw new TypeError("offline"); });
      expect(await httpProbe("http://x/")()).toBe(false);
      expect(f.mock.calls[0]![0]).toBe("http://x/healthz");
    });

    it("gives up after the timeout", async () => {
      vi.useFakeTimers();
      vi.stubGlobal("fetch", (_u: string, init: RequestInit) => new Promise((_res, rej) => init.signal!.addEventListener("abort", () => rej(new Error("aborted")))));
      const p = httpProbe("http://x", { timeoutMs: 1000 })();
      await vi.advanceTimersByTimeAsync(1001);
      expect(await p).toBe(false);
      vi.useRealTimers();
    });

    it("uses no-cors when asked (cross-origin browser)", async () => {
      const f = stubFetch(async () => ({ ok: true, status: 200 }));
      await httpProbe("http://x", { opaque: true })();
      expect(f.mock.calls[0]![1]).toMatchObject({ mode: "no-cors" });
    });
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
