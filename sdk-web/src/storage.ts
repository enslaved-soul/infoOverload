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

/** localStorage when usable; it throws in some private modes and sandboxed iframes, so fall back to memory. */
export function browserStorage(): Storage {
  try {
    const ls = globalThis.localStorage;
    const probe = "__infooverload_probe__";
    ls.setItem(probe, probe);
    ls.removeItem(probe);
    return {
      getItem: (key) => {
        try {
          return ls.getItem(key);
        } catch {
          return null;
        }
      },
      setItem: (key, value) => {
        try {
          ls.setItem(key, value);
        } catch {
          // Quota exceeded or storage revoked; losing persistence is better than throwing into the host app.
        }
      },
      removeItem: (key) => {
        try {
          ls.removeItem(key);
        } catch {
          // ignore
        }
      },
    };
  } catch {
    return new MemoryStorage();
  }
}
