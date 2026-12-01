export type Props = Record<string, unknown>;

export type EventType = "track" | "page" | "screen" | "identify";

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
}

export type SendResult = "ok" | "retry" | "drop";

export interface Transport {
  send(events: EventPayload[]): Promise<SendResult>;
}

/** Synchronous key-value storage; localStorage on the web, an in-memory cache backed by AsyncStorage on React Native. */
export interface Storage {
  getItem(key: string): string | null;
  setItem(key: string, value: string): void;
  removeItem(key: string): void;
}
