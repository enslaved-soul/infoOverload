import { QueueStore } from "./store";
import type { Connectivity, EventPayload, Probe, Storage, Transport } from "./types";

/** The ingestor rejects batches larger than this. */
export const MAX_EVENTS_PER_REQUEST = 500;
const MAX_RETRY_DELAY_MS = 60_000;
const DEFAULT_PROBE_INTERVAL_MS = 10_000;
const MAX_PROBE_DELAY_MS = 60_000;

export interface QueueOptions {
  transport: Transport;
  batchSize: number;
  flushInterval: number;
  maxQueueSize: number;
  storage: Storage;
  /** Storage key prefix for the persisted queue. */
  storageKey: string;
  log?: (...args: unknown[]) => void;
  /** Device connectivity signal; makes going offline/online instant instead of waiting for a failed send. */
  connectivity?: Connectivity;
  /** Reachability check run on a backoff schedule while offline. Without one, the next send attempt is the probe. */
  probe?: Probe;
  /** First delay between probes while offline (grows 1.5x per miss up to 60s). Default 10s. */
  probeIntervalMs?: number;
}

/**
 * Platform-independent event queue shared by the web and React Native SDKs.
 *
 * Online: events are batched in memory and sent (nothing is written to storage on the hot path).
 * Offline: entered when a send gets no response or the device reports no network. Events are written to
 * storage right away (next tick, coalesced), sending pauses, and a cheap probe runs on a backoff schedule
 * until the ingestor answers or the device reports the network is back; then the queue flushes.
 */
export class EventQueue {
  private queue: EventPayload[] = [];
  private inFlight = new Set<EventPayload>();
  private store: QueueStore;
  private timer: ReturnType<typeof setInterval> | undefined;
  private retryAttempt = 0;
  private nextAttemptAt = 0;

  private offline = false;
  private probeTimer: ReturnType<typeof setTimeout> | undefined;
  private probeAttempt = 0;
  private probing = false;
  private persistTimer: ReturnType<typeof setTimeout> | undefined;
  private unsubscribe: (() => void) | undefined;

  constructor(private opts: QueueOptions) {
    this.store = new QueueStore(opts.storage, opts.storageKey);
    const loaded = this.store.load();
    if (loaded.length > opts.maxQueueSize) {
      const dropped = loaded.slice(0, loaded.length - opts.maxQueueSize);
      this.queue = loaded.slice(-opts.maxQueueSize);
      this.store.release(dropped, this.queue);
    } else {
      this.queue = loaded;
    }
  }

  get length(): number {
    return this.queue.length;
  }

  /** True while sends are paused waiting for connectivity. */
  get isOffline(): boolean {
    return this.offline;
  }

  start(): void {
    if (this.timer !== undefined) return;
    this.timer = setInterval(() => void this.sendBatch(), this.opts.flushInterval);
    const c = this.opts.connectivity;
    if (c) {
      this.unsubscribe = c.subscribe((online) => (online ? this.onOnline() : this.enterOffline()));
      if (c.isOnline() === false) this.enterOffline();
    }
    if (this.queue.length > 0) void this.sendBatch();
  }

  stop(): void {
    if (this.timer !== undefined) clearInterval(this.timer);
    this.timer = undefined;
    this.unsubscribe?.();
    this.unsubscribe = undefined;
    if (this.probeTimer !== undefined) clearTimeout(this.probeTimer);
    this.probeTimer = undefined;
    if (this.persistTimer !== undefined) clearTimeout(this.persistTimer);
    this.persistTimer = undefined;
  }

  enqueue(event: EventPayload): void {
    this.queue.push(event);
    if (this.queue.length > this.opts.maxQueueSize) {
      const dropped = this.queue.splice(0, this.queue.length - this.opts.maxQueueSize);
      this.store.release(dropped, this.queue);
      this.opts.log?.(`queue full, dropped ${dropped.length} oldest events`);
    }
    if (this.offline) {
      this.schedulePersist();
      return;
    }
    if (this.queue.length - this.inFlight.size >= this.opts.batchSize) {
      void this.sendBatch();
    }
  }

  /** Public flush: send now, or if offline, look for the network now rather than waiting for the next probe. */
  async flush(): Promise<void> {
    if (this.offline) {
      void this.runProbe();
      return;
    }
    return this.sendBatch();
  }

  /** Internal send; does nothing while offline so timers never poke a dead network (the probe schedule owns that). */
  private async sendBatch(): Promise<void> {
    if (this.offline) return;
    if (this.inFlight.size > 0 || this.queue.length === 0) return;
    if (Date.now() < this.nextAttemptAt) return;

    const batch = this.queue.slice(0, MAX_EVENTS_PER_REQUEST);
    batch.forEach((e) => this.inFlight.add(e));

    let result;
    try {
      result = await this.opts.transport.send(batch);
    } catch {
      result = "retry" as const;
    }

    // Filter by identity rather than splicing: the queue may have been trimmed or drained while the request was in flight.
    const sent = new Set(batch);
    this.inFlight.clear();

    if (result === "offline") {
      this.enterOffline();
      return;
    }

    if (result === "retry") {
      this.retryAttempt++;
      const delay = Math.min(this.opts.flushInterval * 2 ** this.retryAttempt, MAX_RETRY_DELAY_MS);
      this.nextAttemptAt = Date.now() + delay * (0.5 + Math.random() * 0.5);
      this.opts.log?.(`send failed, retrying in ~${Math.round(delay / 1000)}s`);
      this.persistNow(); // the server is struggling; make sure what we hold survives a restart
      return;
    }

    if (result === "drop") {
      this.opts.log?.(`ingestor rejected ${batch.length} events, dropping them`);
    }
    this.queue = this.queue.filter((e) => !sent.has(e));
    this.store.release(batch, this.queue);
    this.retryAttempt = 0;
    this.nextAttemptAt = 0;
    this.probeAttempt = 0;

    if (this.queue.length >= this.opts.batchSize) {
      await this.sendBatch();
    }
  }

  /** Looks for the network now instead of waiting for the next scheduled probe (app returned to the foreground, etc.). */
  checkConnection(): void {
    if (this.offline) void this.runProbe();
  }

  /** Removes and returns events not currently being sent, for a last-chance send on page unload. */
  takeUnsent(): EventPayload[] {
    const unsent = this.queue.filter((e) => !this.inFlight.has(e));
    this.queue = this.queue.filter((e) => this.inFlight.has(e));
    return unsent;
  }

  /** Marks events taken with takeUnsent() as delivered, removing any stored copy. */
  acknowledge(events: EventPayload[]): void {
    this.store.release(events, this.queue);
  }

  /** Puts events back at the front (e.g. when a beacon could not be queued) and persists them. */
  restore(events: EventPayload[]): void {
    this.queue = [...events, ...this.queue].slice(-this.opts.maxQueueSize);
    this.persistNow();
  }

  /** Writes any events not yet in storage. Cheap: only new events are written. */
  persist(): void {
    this.persistNow();
  }

  /** Lets the next flush run now, e.g. when the app returns to the foreground after a failed send. */
  resetBackoff(): void {
    this.retryAttempt = 0;
    this.nextAttemptAt = 0;
  }

  // ---- offline handling ----

  private enterOffline(): void {
    if (this.offline) return;
    this.offline = true;
    this.opts.log?.("offline: storing events and waiting for connectivity");
    this.persistNow();
    this.scheduleProbe(this.probeDelay());
  }

  private goOnline(): void {
    if (!this.offline) return;
    this.offline = false;
    if (this.probeTimer !== undefined) clearTimeout(this.probeTimer);
    this.probeTimer = undefined;
    this.resetBackoff();
    this.opts.log?.("online: sending stored events");
    void this.sendBatch();
  }

  /** The device says it has a network. That is a hint only, so a failed send puts us straight back offline. */
  private onOnline(): void {
    this.resetBackoff();
    if (this.offline) this.goOnline();
    else void this.sendBatch();
  }

  private scheduleProbe(delayMs: number): void {
    if (this.probeTimer !== undefined) clearTimeout(this.probeTimer);
    this.probeTimer = setTimeout(() => void this.runProbe(), delayMs);
  }

  private probeDelay(): number {
    const base = this.opts.probeIntervalMs ?? DEFAULT_PROBE_INTERVAL_MS;
    const d = Math.min(base * 1.5 ** this.probeAttempt, MAX_PROBE_DELAY_MS);
    return d * (0.8 + Math.random() * 0.4);
  }

  private async runProbe(): Promise<void> {
    if (!this.offline || this.probing) return;
    this.probing = true;
    if (this.probeTimer !== undefined) clearTimeout(this.probeTimer);
    this.probeTimer = undefined;
    let ok = false;
    try {
      // Without a probe, optimistically try a real send: a failure lands us back here with a longer delay.
      ok = this.opts.probe ? await this.opts.probe() : true;
    } catch {
      ok = false;
    } finally {
      this.probing = false;
    }
    if (!this.offline) return; // a connectivity event got there first
    if (ok) {
      this.goOnline();
    } else {
      this.probeAttempt++;
      this.scheduleProbe(this.probeDelay());
    }
  }

  // ---- persistence ----

  /** While offline, write new events on the next tick: immediate, but one write for a burst of events rather than one each. */
  private schedulePersist(): void {
    if (this.persistTimer !== undefined) return;
    this.persistTimer = setTimeout(() => {
      this.persistTimer = undefined;
      this.store.save(this.queue);
    }, 0);
  }

  private persistNow(): void {
    if (this.persistTimer !== undefined) clearTimeout(this.persistTimer);
    this.persistTimer = undefined;
    this.store.save(this.queue);
  }
}
