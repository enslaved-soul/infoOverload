import { browserContext, pageProps } from "./context";
import { EventQueue } from "./queue";
import { SessionManager } from "./session";
import { browserStorage } from "./storage";
import { batchUrl, FetchTransport, sendBeacon } from "./transport";
import type { Config, EventContext, EventType, Props, Storage, Transport } from "./types";
import { uuid } from "./uuid";

const KEY_PREFIX = "infooverload:";
const ANON_ID_KEY = `${KEY_PREFIX}anon_id`;
const USER_ID_KEY = `${KEY_PREFIX}user_id`;
const SESSION_KEY = `${KEY_PREFIX}session`;
const QUEUE_KEY = `${KEY_PREFIX}queue`;

export interface ClientDeps {
  storage?: Storage;
  transport?: Transport;
}

export class Client {
  private storage: Storage;
  private queue: EventQueue;
  private session: SessionManager;
  private context: EventContext;
  private url: string;
  private anonId: string;
  private userId: string;
  private debug: boolean;
  private detachLifecycle: () => void = () => {};

  constructor(config: Config, deps: ClientDeps = {}) {
    if (!config.writeKey) throw new Error("infoOverload: writeKey is required");
    if (!config.endpoint) throw new Error("infoOverload: endpoint is required");

    this.debug = config.debug ?? false;
    this.storage = deps.storage ?? browserStorage();
    this.url = batchUrl(config.endpoint, config.writeKey);
    this.context = browserContext(config.appVersion ?? "");
    this.session = new SessionManager(this.storage, SESSION_KEY, config.sessionTimeout ?? 30 * 60_000);

    this.anonId = this.storage.getItem(ANON_ID_KEY) ?? this.newAnonId();
    this.userId = this.storage.getItem(USER_ID_KEY) ?? "";

    this.queue = new EventQueue({
      transport: deps.transport ?? new FetchTransport(this.url),
      batchSize: config.batchSize ?? 20,
      flushInterval: config.flushInterval ?? 5000,
      maxQueueSize: config.maxQueueSize ?? 1000,
      storage: this.storage,
      storageKey: QUEUE_KEY,
      log: this.debug ? (...args) => console.log("[infoOverload]", ...args) : undefined,
    });
    this.queue.start();
    this.attachLifecycle();
  }

  track(eventName: string, props: Props = {}): void {
    if (!eventName) {
      this.log("track called without an event name, ignoring");
      return;
    }
    this.enqueue("track", eventName, props);
  }

  /** Records a page view; call on every route change in single-page apps. */
  page(name = "page_view", props: Props = {}): void {
    this.enqueue("page", name, { ...pageProps(), ...props });
  }

  /** Associates subsequent events with a known user, e.g. after login. */
  identify(userId: string, traits: Props = {}): void {
    if (!userId) {
      this.log("identify called without a user id, ignoring");
      return;
    }
    this.userId = userId;
    this.storage.setItem(USER_ID_KEY, userId);
    this.enqueue("identify", "identify", traits);
  }

  /** Clears the user and starts a fresh anonymous identity and session, e.g. on logout. */
  reset(): void {
    this.userId = "";
    this.storage.removeItem(USER_ID_KEY);
    this.anonId = this.newAnonId();
    this.session.reset();
  }

  flush(): Promise<void> {
    return this.queue.flush();
  }

  /** Stops timers and listeners; queued events are persisted and sent on the next page load. */
  shutdown(): void {
    this.queue.stop();
    this.detachLifecycle();
    this.queue.persist();
  }

  getAnonymousId(): string {
    return this.anonId;
  }

  getUserId(): string {
    return this.userId;
  }

  private enqueue(type: EventType, name: string, props: Props): void {
    const event = {
      event_id: uuid(),
      event_type: type,
      event_name: name,
      time_stamp: new Date().toISOString(),
      user_id: this.userId,
      anon_id: this.anonId,
      session_id: this.session.touch(),
      context: this.context,
      props,
    };
    this.log("queued", event);
    this.queue.enqueue(event);
  }

  private newAnonId(): string {
    const id = uuid();
    this.storage.setItem(ANON_ID_KEY, id);
    return id;
  }

  /** visibilitychange→hidden is the last event reliably fired on mobile; pagehide covers desktop bfcache. */
  private attachLifecycle(): void {
    if (typeof window === "undefined" || typeof document === "undefined") return;

    const onHide = () => {
      const unsent = this.queue.takeUnsent();
      if (unsent.length === 0) return;
      const failed = sendBeacon(this.url, unsent);
      if (failed.length > 0) this.queue.restore(failed);
    };
    const onVisibility = () => {
      if (document.visibilityState === "hidden") onHide();
    };

    document.addEventListener("visibilitychange", onVisibility);
    window.addEventListener("pagehide", onHide);
    this.detachLifecycle = () => {
      document.removeEventListener("visibilitychange", onVisibility);
      window.removeEventListener("pagehide", onHide);
    };
  }

  private log(...args: unknown[]): void {
    if (this.debug) console.log("[infoOverload]", ...args);
  }
}
