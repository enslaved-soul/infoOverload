import type { EventPayload, SendResult, Transport } from "./types";

export function batchUrl(endpoint: string, writeKey: string): string {
  return `${endpoint.replace(/\/+$/, "")}/v1/batch?write_key=${encodeURIComponent(writeKey)}`;
}

export function byteLength(s: string): number {
  return typeof TextEncoder !== "undefined" ? new TextEncoder().encode(s).length : s.length;
}

export interface FetchTransportOptions {
  /**
   * Browsers let a keepalive request outlive the page, but only for bodies under 64KB. Set this to
   * enable keepalive for bodies below that many bytes. Leave unset where it doesn't apply (React Native).
   */
  keepaliveLimitBytes?: number;
}

/**
 * Sends with Content-Type text/plain and the write key in the query string so the request is a
 * CORS "simple request" and skips the preflight OPTIONS round trip. The write key is public anyway.
 */
export class FetchTransport implements Transport {
  constructor(
    private url: string,
    private opts: FetchTransportOptions = {},
  ) {}

  async send(events: EventPayload[]): Promise<SendResult> {
    const body = JSON.stringify(events);
    const limit = this.opts.keepaliveLimitBytes;
    let res: Response;
    try {
      res = await fetch(this.url, {
        method: "POST",
        headers: { "Content-Type": "text/plain" },
        body,
        ...(limit !== undefined ? { keepalive: byteLength(body) < limit } : {}),
      });
    } catch {
      return "retry";
    }
    if (res.ok) return "ok";
    if (res.status === 429 || res.status >= 500) return "retry";
    return "drop";
  }
}
