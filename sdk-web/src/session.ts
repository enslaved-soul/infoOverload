import type { Storage } from "./types";
import { uuid } from "./uuid";

interface StoredSession {
  id: string;
  lastActivity: number;
}

export class SessionManager {
  constructor(
    private storage: Storage,
    private key: string,
    private timeoutMs: number,
  ) {}

  /** Returns the current session id, starting a new session if the last activity is older than the timeout. */
  touch(now: number = Date.now()): string {
    let session = this.read();
    if (!session || now - session.lastActivity > this.timeoutMs) {
      session = { id: uuid(), lastActivity: now };
    } else {
      session.lastActivity = now;
    }
    this.storage.setItem(this.key, JSON.stringify(session));
    return session.id;
  }

  reset(): void {
    this.storage.removeItem(this.key);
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
