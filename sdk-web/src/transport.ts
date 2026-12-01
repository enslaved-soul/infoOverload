import { byteLength, type EventPayload } from "@infooverload/core";

// Browsers cap keepalive fetch and sendBeacon bodies at 64KB; stay under it with some headroom.
export const KEEPALIVE_LIMIT_BYTES = 60_000;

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
