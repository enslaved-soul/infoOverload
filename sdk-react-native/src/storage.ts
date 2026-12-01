import type { Storage } from "@infooverload/core";

/** The slice of AsyncStorage we use. */
export interface AsyncKV {
  getItem(key: string): Promise<string | null>;
  setItem(key: string, value: string): Promise<void>;
  removeItem(key: string): Promise<void>;
}

/**
 * The core needs synchronous storage; AsyncStorage is async. This keeps an in-memory copy of the SDK's
 * own keys (loaded once by `create`) and writes through to AsyncStorage in call order, so the last
 * write for a key always wins and a failing disk never throws into the host app.
 */
export class HydratedStorage implements Storage {
  private cache = new Map<string, string>();
  private writes: Promise<unknown> = Promise.resolve();

  private constructor(private kv: AsyncKV) {}

  /**
   * Loads `keys` into memory. `more` can name further keys once the first batch is readable, for data
   * whose keys are listed in an index (the stored event queue).
   */
  static async create(kv: AsyncKV, keys: string[], more?: (read: (key: string) => string | null) => string[]): Promise<HydratedStorage> {
    const s = new HydratedStorage(kv);
    await s.load(keys);
    if (more) await s.load(more((k) => s.getItem(k)).filter((k) => !s.cache.has(k)));
    return s;
  }

  private async load(keys: string[]): Promise<void> {
    await Promise.all(
      keys.map(async (k) => {
        try {
          const v = await this.kv.getItem(k);
          if (v !== null && v !== undefined) this.cache.set(k, v);
        } catch {
          // Unreadable key: behave as if it was never saved.
        }
      }),
    );
  }

  getItem(key: string): string | null {
    return this.cache.get(key) ?? null;
  }

  setItem(key: string, value: string): void {
    this.cache.set(key, value);
    this.enqueueWrite(() => this.kv.setItem(key, value));
  }

  removeItem(key: string): void {
    this.cache.delete(key);
    this.enqueueWrite(() => this.kv.removeItem(key));
  }

  /** Resolves when every write issued so far has reached AsyncStorage. For tests and graceful shutdown. */
  settled(): Promise<void> {
    return this.writes.then(() => undefined);
  }

  private enqueueWrite(op: () => Promise<void>): void {
    this.writes = this.writes.then(op).catch(() => {
      // Quota or disk error: in-memory state is still correct for this session.
    });
  }
}
