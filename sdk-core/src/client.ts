import { EventQueue } from "./queue";
import { SessionManager } from "./session";
import { STORAGE_KEYS } from "./storage";
import { batchUrl, FetchTransport, httpProbe } from "./transport";
import type { Config, Connectivity, EventContext, EventType, Probe, Props, Storage, Transport } from "./types";
import { uuid } from "./uuid";

export interface BaseClientDeps {
  /** Where identity, session and the unsent queue are persisted. */
  storage: Storage;
  /** Static device/app context stamped on every event. */
  context: EventContext;
  /** Override the HTTP transport (tests). */
  transport?: Transport;
  /** See FetchTransportOptions.keepaliveLimitBytes. */
  keepaliveLimitBytes?: number;
  /** Device connectivity signal (online/offline events, NetInfo). Optional; sends and probes detect outages without it. */
  connectivity?: Connectivity;
  /** Override the offline reachability probe (tests). Defaults to GET <endpoint>/healthz. */
  probe?: Probe;
  /** Probe with no-cors, for cross-origin browser requests. */
  probeOpaque?: boolean;
}

/**
 * Everything except the platform bits: identity, sessions, batching and retry. Platform clients extend
 * this, supply storage and context, and wire their own lifecycle (page hide, app background) after super().
 */
export class BaseClient {
  protected storage: Storage;
  protected queue: EventQueue;
  protected session: SessionManager;
  protected context: EventContext;
  protected url: string;
  protected debug: boolean;
  private anonId: string;
  private userId: string;

  constructor(config: Config, deps: BaseClientDeps) {
    if (!config.writeKey) throw new Error("infoOverload: writeKey is required");
    if (!config.endpoint) throw new Error("infoOverload: endpoint is required");

    this.debug = config.debug ?? false;
    this.storage = deps.storage;
    this.url = batchUrl(config.endpoint, config.writeKey);
    this.context = deps.context;
    this.session = new SessionManager(this.storage, STORAGE_KEYS.session, config.sessionTimeout ?? 30 * 60_000);

    this.anonId = this.storage.getItem(STORAGE_KEYS.anonId) ?? this.newAnonId();
    this.userId = this.storage.getItem(STORAGE_KEYS.userId) ?? "";

    this.queue = new EventQueue({
      transport: deps.transport ?? new FetchTransport(this.url, { keepaliveLimitBytes: deps.keepaliveLimitBytes }),
      batchSize: config.batchSize ?? 20,
      flushInterval: config.flushInterval ?? 5000,
      maxQueueSize: config.maxQueueSize ?? 1000,
      storage: this.storage,
      storageKey: STORAGE_KEYS.queue,
      log: this.debug ? (...args) => console.log("[infoOverload]", ...args) : undefined,
      connectivity: deps.connectivity,
      probe: deps.probe ?? httpProbe(config.endpoint, { opaque: deps.probeOpaque }),
    });
    this.queue.start();
  }

  track(eventName: string, props: Props = {}): void {
    if (!eventName) {
      this.log("track called without an event name, ignoring");
      return;
    }
    this.enqueue("track", eventName, props);
  }

  /**
   * Associates subsequent events with a known user, e.g. after login. `userId` is whatever identifies the person
   * in your system (database id, email hash, ...). `traits` are properties of the person, with keys you choose,
   * e.g. `{ plan: "pro", company: "Acme" }`; each report can then filter or break down by them (`user.plan`).
   */
  identify(userId: string, traits: Props = {}): void {
    if (!userId) {
      this.log("identify called without a user id, ignoring");
      return;
    }
    this.userId = userId;
    this.storage.setItem(STORAGE_KEYS.userId, userId);
    this.enqueue("identify", "identify", traits);
  }

  /**
   * Sets or updates properties of the current person without changing who they are, e.g. after an upgrade:
   * `setUserProperties({ plan: "team" })`. Keys you leave out keep their values; `null` clears one. Before
   * identify() the properties belong to the anonymous visitor.
   */
  setUserProperties(props: Props): void {
    if (!props || Object.keys(props).length === 0) {
      this.log("setUserProperties called without properties, ignoring");
      return;
    }
    this.enqueue("identify", "identify", props);
  }

  /** Clears the user and starts a fresh anonymous identity and session, e.g. on logout. */
  reset(): void {
    this.userId = "";
    this.storage.removeItem(STORAGE_KEYS.userId);
    this.anonId = this.newAnonId();
    this.session.reset();
  }

  flush(): Promise<void> {
    return this.queue.flush();
  }

  /** Stops timers and listeners; queued events are persisted and sent on the next launch. */
  shutdown(): void {
    this.queue.stop();
    this.queue.persist();
  }

  getAnonymousId(): string {
    return this.anonId;
  }

  getUserId(): string {
    return this.userId;
  }

  /**
   * Properties added to every event of a session (platforms override this: the web client adds where the
   * visit came from). The event's own properties win on a clash.
   */
  protected sessionProps(_sessionId: string): Props {
    return {};
  }

  protected enqueue(type: EventType, name: string, props: Props): void {
    const sessionId = this.session.touch();
    const extra = type === "identify" ? {} : this.sessionProps(sessionId);
    const event = {
      event_id: uuid(),
      event_type: type,
      event_name: name,
      time_stamp: new Date().toISOString(),
      user_id: this.userId,
      anon_id: this.anonId,
      session_id: sessionId,
      context: this.context,
      props: Object.keys(extra).length ? { ...extra, ...props } : props,
    };
    this.log("queued", event);
    this.queue.enqueue(event);
  }

  private newAnonId(): string {
    const id = uuid();
    this.storage.setItem(STORAGE_KEYS.anonId, id);
    return id;
  }

  protected log(...args: unknown[]): void {
    if (this.debug) console.log("[infoOverload]", ...args);
  }
}
