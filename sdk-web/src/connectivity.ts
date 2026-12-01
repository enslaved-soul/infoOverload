import type { Connectivity } from "@infooverload/core";

/**
 * navigator.onLine plus the online/offline events. "Offline" is reliable (no network); "online" only means a
 * network interface is up, so the SDK still confirms by sending or probing.
 */
export function browserConnectivity(): Connectivity | undefined {
  if (typeof window === "undefined" || typeof navigator === "undefined" || typeof navigator.onLine !== "boolean") return undefined;
  return {
    isOnline: () => navigator.onLine,
    subscribe(listener) {
      const on = () => listener(true);
      const off = () => listener(false);
      window.addEventListener("online", on);
      window.addEventListener("offline", off);
      return () => {
        window.removeEventListener("online", on);
        window.removeEventListener("offline", off);
      };
    },
  };
}
