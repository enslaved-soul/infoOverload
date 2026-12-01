import type { Storage } from "./types";
import { uuid } from "./uuid";

interface StoredSession {
  id: string;
  lastActivity: number;
}

/** Activity is persisted at most this often; a restart can see a last-activity time up to this much stale. */
const ACTIVITY_WRITE_INTERVAL_MS = 15_000;

export class SessionManager {
  private cached: StoredSession | null | undefined;
  private lastWrite = 0;

  constructor(
    private storage: Storage,
    private key: string,
    private timeoutMs: number,
  ) {}

  /** Returns the current session id, starting a new session if the last activity is older than the timeout. */
  touch(now: number = Date.now()): string {
    // Runs on every tracked event, so keep it to memory: no storage read or write unless the session
    // changes or the activity timestamp is stale enough to be worth saving.
    let session = this.cached === undefined ? (this.cached = this.read()) : this.cached;
    if (!session || now - session.lastActivity > this.timeoutMs) {
      session = { id: uuid(), lastActivity: now };
      this.cached = session;
      this.write(session, now);
    } else {
      session.lastActivity = now;
      if (now - this.lastWrite >= ACTIVITY_WRITE_INTERVAL_MS) this.write(session, now);
    }
    return session.id;
  }

  reset(): void {
    this.cached = undefined;
    this.storage.removeItem(this.key);
  }

  private write(session: StoredSession, now: number): void {
    this.lastWrite = now;
    this.storage.setItem(this.key, JSON.stringify(session));
  }

  private read(): StoredSession | null {
    const raw = this.storage.getItem(this.key);
    if (!raw) return null;
    try {
      const parsed = JSON.parse(raw) as StoredSession;
      if (typeof parsed.id === "string" && typeof parsed.lastActivity === "number") {
        return parsed;
      }
    } catch {
      // corrupted value; start a new session
    }
    return null;
  }
}
