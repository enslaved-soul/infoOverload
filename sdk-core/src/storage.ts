import type { Storage } from "./types";

export class MemoryStorage implements Storage {
  private data = new Map<string, string>();

  getItem(key: string): string | null {
    return this.data.get(key) ?? null;
  }

  setItem(key: string, value: string): void {
    this.data.set(key, value);
  }

  removeItem(key: string): void {
    this.data.delete(key);
  }
}

const KEY_PREFIX = "infooverload:";

/** Every key the SDK persists; the React Native adapter hydrates exactly these at startup. */
export const STORAGE_KEYS = {
  anonId: `${KEY_PREFIX}anon_id`,
  userId: `${KEY_PREFIX}user_id`,
  session: `${KEY_PREFIX}session`,
  queue: `${KEY_PREFIX}queue`,
  groups: `${KEY_PREFIX}groups`,
} as const;
