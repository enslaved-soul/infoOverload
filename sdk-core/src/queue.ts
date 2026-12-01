import type { EventPayload, Storage, Transport } from "./types";

/** The ingestor rejects batches larger than this. */
export const MAX_EVENTS_PER_REQUEST = 500;
const MAX_RETRY_DELAY_MS = 60_000;

export interface QueueOptions {
  transport: Transport;
  batchSize: number;
  flushInterval: number;
  maxQueueSize: number;
  storage: Storage;
  storageKey: string;
  log?: (...args: unknown[]) => void;
}

/**
 * Platform-independent event queue: batches events, retries with exponential backoff,
 * and persists unsent events so they survive a reload. Shared by the web and React Native SDKs.
 */
export class EventQueue {
  private queue: EventPayload[] = [];
  private inFlight = new Set<EventPayload>();
  private timer: ReturnType<typeof setInterval> | undefined;
  private retryAttempt = 0;
  private nextAttemptAt = 0;
  /** True once persist() has written the queue, so later flushes keep the stored copy accurate. */
  private persisted = false;

  constructor(private opts: QueueOptions) {
    this.queue = this.loadPersisted();
  }

  get length(): number {
    return this.queue.length;
  }

  start(): void {
    if (this.timer !== undefined) return;
    this.timer = setInterval(() => void this.flush(), this.opts.flushInterval);
    if (this.queue.length > 0) void this.flush();
  }

  stop(): void {
    if (this.timer !== undefined) clearInterval(this.timer);
    this.timer = undefined;
  }

  enqueue(event: EventPayload): void {
    this.queue.push(event);
    if (this.queue.length > this.opts.maxQueueSize) {
      const dropped = this.queue.splice(0, this.queue.length - this.opts.maxQueueSize);
      this.opts.log?.(`queue full, dropped ${dropped.length} oldest events`);
    }
    if (this.queue.length - this.inFlight.size >= this.opts.batchSize) {
      void this.flush();
    }
  }

  async flush(): Promise<void> {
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

    if (result === "retry") {
      this.retryAttempt++;
      const delay = Math.min(this.opts.flushInterval * 2 ** this.retryAttempt, MAX_RETRY_DELAY_MS);
      this.nextAttemptAt = Date.now() + delay * (0.5 + Math.random() * 0.5);
      this.opts.log?.(`send failed, retrying in ~${Math.round(delay / 1000)}s`);
      return;
    }

    if (result === "drop") {
      this.opts.log?.(`ingestor rejected ${batch.length} events, dropping them`);
    }
    this.queue = this.queue.filter((e) => !sent.has(e));
    this.retryAttempt = 0;
    this.nextAttemptAt = 0;
    // A stored copy still lists events we just sent; without this, a crash would resend them,
    // and an unconditional remove would lose the unsent remainder.
    if (this.persisted) this.persist();

    if (this.queue.length >= this.opts.batchSize) {
      await this.flush();
    }
  }

  /** Removes and returns events not currently being sent, for a last-chance send on page unload. */
  takeUnsent(): EventPayload[] {
    const unsent = this.queue.filter((e) => !this.inFlight.has(e));
    this.queue = this.queue.filter((e) => this.inFlight.has(e));
    return unsent;
  }

  /** Puts events back at the front (e.g. when a beacon could not be queued) and persists the whole queue. */
  restore(events: EventPayload[]): void {
    this.queue = [...events, ...this.queue].slice(-this.opts.maxQueueSize);
    this.persist();
  }

  persist(): void {
    if (this.queue.length === 0) {
      this.opts.storage.removeItem(this.opts.storageKey);
      this.persisted = false;
      return;
    }
    this.opts.storage.setItem(this.opts.storageKey, JSON.stringify(this.queue));
    this.persisted = true;
  }

  /** Lets the next flush run now, e.g. when the app returns to the foreground after being offline. */
  resetBackoff(): void {
    this.retryAttempt = 0;
    this.nextAttemptAt = 0;
  }

  private loadPersisted(): EventPayload[] {
    const raw = this.opts.storage.getItem(this.opts.storageKey);
    if (!raw) return [];
    this.opts.storage.removeItem(this.opts.storageKey);
    try {
      const parsed = JSON.parse(raw);
      return Array.isArray(parsed) ? parsed.slice(-this.opts.maxQueueSize) : [];
    } catch {
      return [];
    }
  }
}
