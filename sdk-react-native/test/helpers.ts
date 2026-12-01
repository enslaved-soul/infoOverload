import type { EventPayload, SendResult, Transport } from "@infooverload/core";
import type { AppStateLike } from "../src/client";
import type { AsyncKV } from "../src/storage";

/** AsyncStorage stand-in with real async behaviour (and a shared `data` map to simulate app restarts). */
export class FakeAsyncKV implements AsyncKV {
  constructor(public data = new Map<string, string>()) {}
  async getItem(k: string) { await Promise.resolve(); return this.data.get(k) ?? null; }
  async setItem(k: string, v: string) { await Promise.resolve(); this.data.set(k, v); }
  async removeItem(k: string) { await Promise.resolve(); this.data.delete(k); }
}

export class FakeAppState implements AppStateLike {
  currentState = "active";
  private listeners = new Set<(s: string) => void>();
  addEventListener(_t: "change", l: (s: string) => void) {
    this.listeners.add(l);
    return { remove: () => this.listeners.delete(l) };
  }
  emit(state: string) { this.currentState = state; [...this.listeners].forEach((l) => l(state)); }
  get listenerCount() { return this.listeners.size; }
}

export class FakeTransport implements Transport {
  sent: EventPayload[] = [];
  results: SendResult[] = [];
  async send(events: EventPayload[]): Promise<SendResult> {
    const r = this.results.shift() ?? "ok";
    if (r === "ok") this.sent.push(...events);
    return r;
  }
}

export const IOS = { OS: "ios", Version: "17.4" };
export const flushMicrotasks = () => new Promise<void>((r) => setTimeout(r, 0));
