export type Props = Record<string, unknown>;

export type EventType = "track" | "page" | "screen" | "identify" | "group";

export interface EventContext {
  platform: string;
  app_version: string;
  os_version: string;
  device_model: string;
}

/** Wire format accepted by the ingestor's POST /v1/batch. */
export interface EventPayload {
  event_id: string;
  event_type: EventType;
  event_name: string;
  time_stamp: string;
  user_id: string;
  anon_id: string;
  session_id: string;
  context: EventContext;
  props: Props;
  /** The accounts (teams, workspaces…) the event belongs to: group type → key. Omitted when none. */
  groups?: Record<string, string>;
}

export interface Config {
  /** Project write key issued by the ingestor (INGESTOR_WRITE_KEYS). */
  writeKey: string;
  /** Ingestor base URL, e.g. https://ingest.example.com */
  endpoint: string;
  /** Send once this many events are queued. Default 20. */
  batchSize?: number;
  /** Send queued events at least this often, in ms. Default 5000. */
  flushInterval?: number;
  /** Oldest events are dropped beyond this. Default 1000. */
  maxQueueSize?: number;
  /** A new session starts after this much inactivity, in ms. Default 30 minutes. */
  sessionTimeout?: number;
  /** Your app's version, stored as context.app_version. */
  appVersion?: string;
  /** Log SDK activity to the console. */
  debug?: boolean;
  /**
   * Adds where sessions come from to every event, and initial_* (the first source ever, kept on the device).
   * Web: utm_* tags and referring_domain of the page each session started on. React Native: utm_* tags of the
   * deep link that opened the session. Default true.
   */
  attribution?: boolean;
}

/**
 * ok: accepted. drop: rejected for good (bad key, malformed). retry: reachable but not accepted right now
 * (5xx, 429), back off. offline: no response at all (no network, DNS, server down), so store events and
 * wait for connectivity.
 */
export type SendResult = "ok" | "retry" | "drop" | "offline";

export interface Transport {
  send(events: EventPayload[]): Promise<SendResult>;
}

/** Synchronous key-value storage; localStorage on the web, an in-memory cache backed by AsyncStorage on React Native. */
export interface Storage {
  getItem(key: string): string | null;
  setItem(key: string, value: string): void;
  removeItem(key: string): void;
}

/** Device connectivity signal (browser online/offline events, React Native NetInfo). */
export interface Connectivity {
  /** Current state, or undefined when not known yet. */
  isOnline(): boolean | undefined;
  /** Calls back on every change. "online" is a hint (a captive portal still says online); sending or probing confirms. */
  subscribe(listener: (online: boolean) => void): () => void;
}

/** Cheap reachability check used while offline; resolves true once the ingestor answers. */
export type Probe = () => Promise<boolean>;
