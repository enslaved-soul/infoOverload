import { MemoryStorage, type Storage } from "@infooverload/core";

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
