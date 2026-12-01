import type { EventPayload, SendResult, Transport } from "./types";

// Browsers cap keepalive fetch and sendBeacon bodies at 64KB; stay under it with some headroom.
const KEEPALIVE_LIMIT_BYTES = 60_000;

/**
 * Sends with Content-Type text/plain and the write key in the query string so the request is a
 * CORS "simple request" and skips the preflight OPTIONS round trip. The write key is public anyway.
 */
export function batchUrl(endpoint: string, writeKey: string): string {
  return `${endpoint.replace(/\/+$/, "")}/v1/batch?write_key=${encodeURIComponent(writeKey)}`;
}

export class FetchTransport implements Transport {
  constructor(private url: string) {}

  async send(events: EventPayload[]): Promise<SendResult> {
    const body = JSON.stringify(events);
    let res: Response;
    try {
      res = await fetch(this.url, {
        method: "POST",
        headers: { "Content-Type": "text/plain" },
        body,
        // keepalive lets the request finish if the page unloads mid-send, but only for small bodies.
        keepalive: byteLength(body) < KEEPALIVE_LIMIT_BYTES,
      });
    } catch {
      return "retry";
    }
    if (res.ok) return "ok";
    if (res.status === 429 || res.status >= 500) return "retry";
    return "drop";
  }
}

/** Sends events with navigator.sendBeacon in 64KB-safe chunks. Returns the events that could not be queued. */
export function sendBeacon(url: string, events: EventPayload[]): EventPayload[] {
  if (typeof navigator === "undefined" || typeof navigator.sendBeacon !== "function") {
    return events;
  }
  const failed: EventPayload[] = [];
  for (const chunk of chunkBySize(events, KEEPALIVE_LIMIT_BYTES)) {
    const ok = navigator.sendBeacon(url, new Blob([JSON.stringify(chunk)], { type: "text/plain" }));
    if (!ok) failed.push(...chunk);
  }
  return failed;
}

function chunkBySize(events: EventPayload[], limit: number): EventPayload[][] {
  const chunks: EventPayload[][] = [];
  let current: EventPayload[] = [];
  let size = 2;
  for (const ev of events) {
    const evSize = byteLength(JSON.stringify(ev)) + 1;
    if (current.length > 0 && size + evSize > limit) {
      chunks.push(current);
      current = [];
      size = 2;
    }
    current.push(ev);
    size += evSize;
  }
  if (current.length > 0) chunks.push(current);
  return chunks;
}

function byteLength(s: string): number {
  return new TextEncoder().encode(s).length;
}
