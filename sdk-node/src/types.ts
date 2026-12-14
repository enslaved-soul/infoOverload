export type Properties = Record<string, unknown>;

/** A point in time: a Date, an ISO 8601 string with a timezone (`2024-05-01T12:00:00Z`), or epoch milliseconds. */
export type Timestamp = Date | string | number;

export interface TrackParams {
  /** Your id for the person. At least one of userId and anonymousId is required. */
  userId?: string;
  /** An anonymous id (e.g. the one the web SDK generated for this visitor). */
  anonymousId?: string;
  /** Event name, e.g. "payment_succeeded". */
  event: string;
  /** Any JSON-serializable object. */
  properties?: Properties;
  /** When it happened. Defaults to now; pass it for backfills or delayed jobs. */
  timestamp?: Timestamp;
  /** Stable id for this event (max 128 chars). The backend skips duplicates, so retries with the same id are safe. Defaults to a random uuid. */
  eventId?: string;
  /**
   * The groups this event counts toward, by type: `{ company: "acme" }`. Reports can then count companies instead of
   * people. Types are lowercase (`^[a-z][a-z0-9_]{0,31}$`), keys at most 200 bytes, at most 5 types.
   */
  groups?: Groups;
}

/** Group type → group key, e.g. `{ company: "acme", workspace: "ws_81" }`. */
export type Groups = Record<string, string>;

export interface GroupParams {
  /** The person doing it. At least one of userId and anonymousId is required. */
  userId?: string;
  anonymousId?: string;
  /** e.g. "company", "team", "workspace". Lowercase letters, digits and `_`, starting with a letter, at most 32. */
  groupType: string;
  /** Your id for the group, e.g. the company's id. At most 200 bytes. */
  groupKey: string;
  /** Group properties to set (`name`, `plan`, `seats`...). Keys you leave out keep their values; `null` clears one. */
  traits?: Properties;
  timestamp?: Timestamp;
  eventId?: string;
}

export interface IdentifyParams {
  /** Your id for the person. Required. */
  userId: string;
  /** Links this anonymous id to the user, so earlier anonymous events count as theirs. */
  anonymousId?: string;
  /** Person properties to set. Keys you leave out keep their values; `null` clears one. */
  traits?: Properties;
  timestamp?: Timestamp;
  eventId?: string;
}

export interface Logger {
  debug(...args: unknown[]): void;
  warn(...args: unknown[]): void;
}

/** The subset of the Fetch API the SDK uses, so tests or custom HTTP stacks can stand in for global fetch. */
export type FetchLike = (
  url: string,
  init: { method: string; headers: Record<string, string>; body: string; signal: AbortSignal },
) => Promise<{ status: number; headers: { get(name: string): string | null }; text(): Promise<string> }>;

export interface InfoOverloadOptions {
  /** Project write key (Dashboard → Settings → API keys). */
  writeKey: string;
  /** Ingest gateway base URL, e.g. https://ingest.example.com */
  endpoint: string;
  /** Send once this many events are queued. Default 50. */
  flushAt?: number;
  /** Send queued events at least this often, in ms. Default 5000. */
  flushInterval?: number;
  /** Events held in memory at most; the oldest are dropped beyond this. Default 10000. */
  maxQueueSize?: number;
  /** Retries per batch on 429, 5xx, timeouts and network errors, with exponential backoff. Default 5. */
  maxRetries?: number;
  /** Per-request timeout in ms. Default 10000. */
  timeout?: number;
  /** Stored as context.app_version on every event. */
  appVersion?: string;
  /** Log every send. Warnings (dropped events, bad input) are logged regardless. */
  debug?: boolean;
  /** Flush queued events when Node's event loop empties (`beforeExit`). Default true. */
  flushOnExit?: boolean;
  /** Where messages go. Default console. */
  logger?: Logger;
  /** HTTP implementation. Default global fetch. */
  fetch?: FetchLike;
  /** Waits between retries. Override in tests. */
  sleep?: (ms: number) => Promise<void>;
}

export interface EventContext {
  platform: string;
  app_version: string;
  os_version: string;
  device_model: string;
}

/** Wire format accepted by the ingestor's POST /v1/batch. */
export interface EventPayload {
  event_id: string;
  event_type: "track" | "identify" | "group";
  event_name: string;
  time_stamp: string;
  user_id: string;
  anon_id: string;
  session_id: string;
  context: EventContext;
  props: Properties;
  groups?: Groups;
}
