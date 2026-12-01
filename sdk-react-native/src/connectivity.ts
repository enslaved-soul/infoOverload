import type { Connectivity } from "@infooverload/core";

interface NetState {
  isConnected?: boolean | null;
  isInternetReachable?: boolean | null;
}

/** The slice of @react-native-community/netinfo we use. */
export interface NetInfoLike {
  addEventListener(listener: (state: NetState) => void): () => void;
  fetch(): Promise<NetState>;
}

// null/undefined mean "not determined yet"; only an explicit false counts as offline.
const toOnline = (s: NetState): boolean => s.isConnected !== false && s.isInternetReachable !== false;

export function netInfoConnectivity(netinfo: NetInfoLike): Connectivity {
  let last: boolean | undefined;
  netinfo.fetch().then((s) => (last ??= toOnline(s))).catch(() => {});
  return {
    isOnline: () => last,
    subscribe(listener) {
      // NetInfo reports the current state right after subscribing, so an app that starts offline finds out at once.
      return netinfo.addEventListener((s) => {
        last = toOnline(s);
        listener(last);
      });
    },
  };
}
