import { randomUUID } from "node:crypto";
import type {
  EventContext,
  EventPayload,
  FetchLike,
  GroupParams,
  Groups,
  IdentifyParams,
  InfoOverloadOptions,
  Logger,
  Properties,
  Timestamp,
  TrackParams,
} from "./types";

export const VERSION = "0.1.0";

/** Limits enforced by the ingestor (ingestor/internal/api/handler.go). */
export const MAX_BATCH_EVENTS = 500;
export const MAX_BATCH_BYTES = 1 << 20;
const MAX_EVENT_ID_LENGTH = 128;
/** Group limits, as the ingestor applies them (ingestor/internal/event/event.go). */
export const MAX_GROUPS = 5;
const MAX_GROUP_KEY_BYTES = 200;
const GROUP_TYPE = /^[a-z][a-z0-9_]{0,31}$/;

const BASE_RETRY_MS = 1000;
const MAX_RETRY_MS = 30_000;

interface QueuedEvent {
  json: string;
  bytes: number;
}

type SendOutcome =
  | { kind: "ok"; dropped: number }
  | { kind: "drop"; reason: string }
  | { kind: "retry"; reason: string; retryAfterMs?: number };

const consoleLogger: Logger = {
  debug: (...args) => console.debug("[infoOverload]", ...args),
  warn: (...args) => console.warn("[infoOverload]", ...args),
};

/**
 * Server-side client. Events are queued in memory and sent in batches in the background; `track()` does no I/O.
 * Call `await flush()` before a serverless function returns and `await shutdown()` when the process stops.
 */
export class InfoOverload {
  private readonly url: string;
  private readonly writeKey: string;
  private readonly flushAt: number;
  private readonly maxQueueSize: number;
  private readonly maxRetries: number;
  private readonly timeout: number;
  private readonly debug: boolean;
  private readonly logger: Logger;
  private readonly fetchImpl: FetchLike;
  private readonly sleep: (ms: number) => Promise<void>;
  private readonly context: EventContext;

  private queue: QueuedEvent[] = [];
  /** Tail of the chain of drains; drains never run concurrently. */
  private running: Promise<void> = Promise.resolve();
  /** A drain that is scheduled but hasn't started: it will pick up everything queued so far. */
  private pending: Promise<void> | null = null;
  private timer: ReturnType<typeof setInterval> | undefined;
  private exitHandler: (() => void) | undefined;
  private closed = false;
  private overflowLogged = false;

  constructor(options: InfoOverloadOptions) {
    if (!options?.writeKey) throw new Error("infoOverload: writeKey is required");
    if (!options.endpoint) throw new Error("infoOverload: endpoint is required");

    this.writeKey = options.writeKey;
    this.url = `${options.endpoint.replace(/\/+$/, "")}/v1/batch`;
    this.flushAt = Math.max(1, Math.min(options.flushAt ?? 50, MAX_BATCH_EVENTS));
    this.maxQueueSize = Math.max(1, options.maxQueueSize ?? 10_000);
    this.maxRetries = Math.max(0, options.maxRetries ?? 5);
    this.timeout = options.timeout ?? 10_000;
    this.debug = options.debug ?? false;
    this.logger = options.logger ?? consoleLogger;
    this.sleep = options.sleep ?? ((ms) => new Promise((resolve) => setTimeout(resolve, ms)));

    const f = options.fetch ?? (globalThis.fetch as unknown as FetchLike | undefined);
    if (!f) throw new Error("infoOverload: global fetch is unavailable (Node 18+ required), pass options.fetch");
    this.fetchImpl = f;

    this.context = {
      platform: "node",
      app_version: options.appVersion ?? "",
      os_version: runtimeVersion(),
      device_model: "server",
    };

    this.timer = setInterval(() => {
      if (this.queue.length > 0) void this.flush();
    }, options.flushInterval ?? 5000);
    // Don't keep the process alive just for the timer; beforeExit takes care of what's left.
    this.timer.unref?.();

    if ((options.flushOnExit ?? true) && typeof process !== "undefined" && typeof process.on === "function") {
      // beforeExit fires when the event loop is empty. Starting a flush schedules I/O, which keeps the process
      // alive until it is done; then beforeExit fires again with an empty queue and the process exits.
      // It does not fire on process.exit() or signals: call shutdown() there.
      this.exitHandler = () => {
        if (this.queue.length > 0) void this.flush();
      };
      process.on("beforeExit", this.exitHandler);
    }
  }

  /** Records an event for a person. Invalid input is logged and ignored, never thrown. */
  track(params: TrackParams): void {
    if (!this.accepting("track")) return;
    if (!params || typeof params !== "object") {
      this.logger.warn("track: expected an object like { userId, event, properties }; ignoring");
      return;
    }
    if (typeof params.event !== "string" || params.event.trim() === "") {
      this.logger.warn("track: `event` must be a non-empty string; ignoring");
      return;
    }
    const groups = this.cleanGroups("track", params.groups);
    if (groups === null) return;
    this.build("track", params.event, params, params.properties, groups);
  }

  /**
   * Puts a person in a group (a company, team or workspace) and sets the group's properties (`traits`). Events only
   * count toward a group when they carry it, so also pass `groups` to `track()` for that person's events.
   */
  group(params: GroupParams): void {
    if (!this.accepting("group")) return;
    if (!params || typeof params !== "object") {
      this.logger.warn("group: expected an object like { userId, groupType, groupKey, traits }; ignoring");
      return;
    }
    const groups = this.cleanGroups("group", { [String(params.groupType)]: params.groupKey as string });
    if (groups === null || groups === undefined) return;
    this.build("group", "$group", params, params.traits, groups);
  }

  /**
   * Sets properties of a person (`traits`): keys you leave out keep their values, `null` clears one. Passing
   * `anonymousId` too links that anonymous id to the user, so their earlier anonymous events count as theirs.
   */
  identify(params: IdentifyParams): void {
    if (!this.accepting("identify")) return;
    if (!params || typeof params !== "object") {
      this.logger.warn("identify: expected an object like { userId, traits }; ignoring");
      return;
    }
    if (normalizeId(params.userId) === "") {
      this.logger.warn("identify: `userId` is required; ignoring");
      return;
    }
    this.build("identify", "identify", params, params.traits);
  }

  /** Sends everything queued so far. Resolves once it is delivered, rejected by the server or out of retries; never rejects. */
  flush(): Promise<void> {
    if (this.pending) return this.pending;
    const p = this.running.then(() => {
      this.pending = null;
      return this.drain();
    });
    this.pending = p;
    this.running = p;
    return p;
  }

  /** Flushes, then stops the timer and exit hook. Later calls to track/identify are ignored. */
  async shutdown(): Promise<void> {
    if (!this.closed) {
      this.closed = true;
      if (this.timer !== undefined) clearInterval(this.timer);
      this.timer = undefined;
      if (this.exitHandler) process.off("beforeExit", this.exitHandler);
      this.exitHandler = undefined;
    }
    await this.flush();
  }

  // ---- building events ----

  private accepting(method: string): boolean {
    if (this.closed) this.logger.warn(`${method} called after shutdown(); ignoring`);
    return !this.closed;
  }

  /** Validates groups; logs and returns null if any entry is invalid, so the event isn't sent with wrong groups. */
  private cleanGroups(method: string, groups: unknown): Groups | undefined | null {
    if (groups === undefined || groups === null) return undefined;
    if (typeof groups !== "object" || Array.isArray(groups)) {
      this.logger.warn(`${method}: groups must be an object like { company: "acme" }; ignoring the event`);
      return null;
    }
    const out: Groups = {};
    const entries = Object.entries(groups as Record<string, unknown>);
    if (entries.length > MAX_GROUPS) {
      this.logger.warn(`${method}: at most ${MAX_GROUPS} group types per event; ignoring the event`);
      return null;
    }
    for (const [type, key] of entries) {
      if (!GROUP_TYPE.test(type)) {
        this.logger.warn(`${method}: group type "${type}" must be lowercase letters, digits and _ (at most 32); ignoring the event`);
        return null;
      }
      if (typeof key !== "string" || key === "" || Buffer.byteLength(key, "utf8") > MAX_GROUP_KEY_BYTES) {
        this.logger.warn(`${method}: the ${type} key must be a non-empty string of at most ${MAX_GROUP_KEY_BYTES} bytes; ignoring the event`);
        return null;
      }
      out[type] = key;
    }
    return entries.length ? out : undefined;
  }

  private build(
    type: EventPayload["event_type"],
    name: string,
    params: { userId?: unknown; anonymousId?: unknown; timestamp?: Timestamp; eventId?: unknown },
    props: unknown,
    groups?: Groups,
  ): void {
    const userId = normalizeId(params.userId);
    const anonId = normalizeId(params.anonymousId);
    if (userId === null || anonId === null) {
      this.logger.warn(`${type}: userId and anonymousId must be strings; ignoring "${name}"`);
      return;
    }
    if (userId === "" && anonId === "") {
      this.logger.warn(`${type}: userId or anonymousId is required; ignoring "${name}"`);
      return;
    }
    if (props !== undefined && props !== null && (typeof props !== "object" || Array.isArray(props))) {
      this.logger.warn(`${type}: properties must be an object; ignoring "${name}"`);
      return;
    }
    const time = toISOTime(params.timestamp);
    if (time === null) {
      this.logger.warn(`${type}: invalid timestamp ${String(params.timestamp)}; ignoring "${name}"`);
      return;
    }
    let eventId: string;
    if (params.eventId === undefined || params.eventId === null || params.eventId === "") {
      eventId = randomUUID();
    } else if (typeof params.eventId !== "string" || params.eventId.length > MAX_EVENT_ID_LENGTH) {
      this.logger.warn(`${type}: eventId must be a string of at most ${MAX_EVENT_ID_LENGTH} characters; ignoring "${name}"`);
      return;
    } else {
      eventId = params.eventId;
    }

    const payload: EventPayload = {
      event_id: eventId,
      event_type: type,
      event_name: name,
      time_stamp: time,
      user_id: userId,
      anon_id: anonId,
      session_id: "",
      context: this.context,
      props: (props as Properties | null | undefined) ?? {},
    };
    if (groups) payload.groups = groups;
    this.enqueue(payload);
  }

  private enqueue(payload: EventPayload): void {
    let json: string;
    try {
      json = JSON.stringify(payload);
    } catch (err) {
      this.logger.warn(`could not serialize "${payload.event_name}" (${String(err)}); ignoring`);
      return;
    }
    const bytes = Buffer.byteLength(json, "utf8");
    if (bytes + 2 > MAX_BATCH_BYTES) {
      this.logger.warn(`"${payload.event_name}" is ${bytes} bytes, over the 1 MiB request limit; dropping it`);
      return;
    }
    this.queue.push({ json, bytes });
    if (this.queue.length > this.maxQueueSize) {
      this.queue.shift();
      if (!this.overflowLogged) {
        this.overflowLogged = true;
        this.logger.warn(`queue full (${this.maxQueueSize} events), dropping the oldest. Is the endpoint reachable?`);
      }
    }
    if (this.debug) this.logger.debug("queued", payload.event_name, payload.event_id);
    if (this.queue.length >= this.flushAt) void this.flush();
  }

  // ---- sending ----

  /** Sends the events queued when it started (not ones added meanwhile, so a busy client can't keep flush() waiting forever). */
  private async drain(): Promise<void> {
    let remaining = this.queue.length;
    while (remaining > 0 && this.queue.length > 0) {
      const batch = this.takeBatch(remaining);
      remaining -= batch.length;
      try {
        await this.sendWithRetry(batch);
      } catch (err) {
        this.logger.warn(`unexpected error sending ${batch.length} events, dropping them:`, err);
      }
    }
    if (this.queue.length === 0) this.overflowLogged = false;
  }

  /** Takes events off the front of the queue, up to the server's per-request event count and body size. */
  private takeBatch(max: number): QueuedEvent[] {
    const limit = Math.min(max, MAX_BATCH_EVENTS);
    let n = 0;
    let size = 2; // [ ]
    for (const ev of this.queue) {
      if (n >= limit) break;
      const next = size + ev.bytes + (n > 0 ? 1 : 0);
      if (n > 0 && next > MAX_BATCH_BYTES) break;
      size = next;
      n++;
    }
    return this.queue.splice(0, n);
  }

  private async sendWithRetry(batch: QueuedEvent[]): Promise<void> {
    const body = `[${batch.map((e) => e.json).join(",")}]`;
    for (let attempt = 0; ; attempt++) {
      const outcome = await this.post(body);
      if (outcome.kind === "ok") {
        if (this.debug) this.logger.debug(`sent ${batch.length} events`);
        if (outcome.dropped > 0) {
          this.logger.warn(
            `server dropped ${outcome.dropped} of ${batch.length} events as older than its max event age (INGEST_MAX_EVENT_AGE, 30 days by default)`,
          );
        }
        return;
      }
      if (outcome.kind === "drop") {
        this.logger.warn(`server rejected ${batch.length} events (${outcome.reason}); dropping them`);
        return;
      }
      if (attempt >= this.maxRetries) {
        this.logger.warn(`giving up on ${batch.length} events after ${attempt + 1} attempts (${outcome.reason})`);
        return;
      }
      const backoff = Math.min(BASE_RETRY_MS * 2 ** attempt, MAX_RETRY_MS) * (0.5 + Math.random() * 0.5);
      const delay = Math.min(Math.max(backoff, outcome.retryAfterMs ?? 0), MAX_RETRY_MS);
      if (this.debug) this.logger.debug(`send failed (${outcome.reason}), retrying in ${Math.round(delay)} ms`);
      await this.sleep(delay);
    }
  }

  private async post(body: string): Promise<SendOutcome> {
    const ctl = new AbortController();
    const timer = setTimeout(() => ctl.abort(), this.timeout);
    try {
      const res = await this.fetchImpl(this.url, {
        method: "POST",
        headers: {
          "Content-Type": "application/json",
          "X-Write-Key": this.writeKey,
          "User-Agent": `infooverload-node/${VERSION}`,
        },
        body,
        signal: ctl.signal,
      });
      const text = await res.text().catch(() => "");
      if (res.status >= 200 && res.status < 300) {
        return { kind: "ok", dropped: Number(res.headers.get("X-Events-Dropped")) || 0 };
      }
      const reason = `HTTP ${res.status}${text ? `: ${text.trim().slice(0, 200)}` : ""}`;
      if (res.status === 429 || res.status >= 500) {
        const retryAfter = Number(res.headers.get("Retry-After"));
        return { kind: "retry", reason, retryAfterMs: retryAfter > 0 ? retryAfter * 1000 : undefined };
      }
      return { kind: "drop", reason };
    } catch (err) {
      const reason = ctl.signal.aborted ? `timed out after ${this.timeout} ms` : `network error: ${errorMessage(err)}`;
      return { kind: "retry", reason };
    } finally {
      clearTimeout(timer);
    }
  }
}

function runtimeVersion(): string {
  if (typeof process === "undefined") return "unknown";
  return `Node ${process.versions?.node ?? "unknown"} ${process.platform}`;
}

/** "" for missing, null for unusable, numbers become strings. */
function normalizeId(v: unknown): string | null {
  if (v === undefined || v === null) return "";
  if (typeof v === "string") return v.trim();
  if (typeof v === "number" && Number.isFinite(v)) return String(v);
  return null;
}

function toISOTime(ts: Timestamp | undefined): string | null {
  if (ts === undefined || ts === null) return new Date().toISOString();
  let d: Date;
  if (ts instanceof Date) d = ts;
  else if (typeof ts === "string" || typeof ts === "number") d = new Date(ts);
  else return null;
  return Number.isNaN(d.getTime()) ? null : d.toISOString();
}

function errorMessage(err: unknown): string {
  if (err instanceof Error) {
    const cause = (err as { cause?: unknown }).cause;
    return cause instanceof Error ? `${err.message} (${cause.message})` : err.message;
  }
  return String(err);
}
