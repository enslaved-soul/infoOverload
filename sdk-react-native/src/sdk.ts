import { MemoryStorage, queueStorageKeys, STORAGE_KEYS, type Connectivity, type Props, type Transport } from "@infooverload/core";
import { ATTRIBUTION_KEYS, RNClient, type AppStateLike, type RNConfig } from "./client";
import type { LinkingLike } from "./deeplink";
import type { PlatformLike } from "./context";
import { HydratedStorage, type AsyncKV } from "./storage";

export interface NativeModules {
  Platform: PlatformLike;
  AppState: AppStateLike;
  Linking?: LinkingLike;
  /** Resolves the app's AsyncStorage, or null when it isn't installed. */
  defaultStorage?: () => AsyncKV | null;
  /** Resolves NetInfo-based connectivity, or null when @react-native-community/netinfo isn't installed. */
  defaultConnectivity?: () => Connectivity | null;
  /** Test hook. */
  transport?: Transport;
}

export interface RNConfigWithStorage extends RNConfig {
  /** Custom persistence (default: @react-native-async-storage/async-storage). */
  storage?: AsyncKV;
}

const MAX_PENDING = 100;
/** How long init waits for the launch link; it is normally there at once. */
const INITIAL_URL_TIMEOUT_MS = 1500;

function launchURL(linking: LinkingLike | undefined): Promise<string | null> {
  if (!linking) return Promise.resolve(null);
  return new Promise((resolve) => {
    const t = setTimeout(() => resolve(null), INITIAL_URL_TIMEOUT_MS);
    Promise.resolve()
      .then(() => linking.getInitialURL())
      .then((u) => resolve(typeof u === "string" ? u : null), () => resolve(null))
      .finally(() => clearTimeout(t));
  });
}

/**
 * Module-level API: `init` once, then `track`/`screen`/... from anywhere. `init` is async because storage
 * must be loaded first; calls made before it finishes are buffered and replayed in order, so apps can call
 * `init()` without awaiting it.
 */
export function createSDK(native: NativeModules) {
  let client: RNClient | undefined;
  let starting: Promise<RNClient> | undefined;
  const pending: Array<(c: RNClient) => void> = [];

  async function start(config: RNConfigWithStorage): Promise<RNClient> {
    const kv = config.storage ?? native.defaultStorage?.() ?? null;
    let storage;
    if (kv) {
      // The stored event queue lives in numbered segments listed by an index, so load the index first, then those.
      const { queue: queuePrefix, ...rest } = STORAGE_KEYS;
      storage = await HydratedStorage.create(kv, [...Object.values(rest), ...Object.values(ATTRIBUTION_KEYS), ...queueStorageKeys(queuePrefix, () => null)], (read) =>
        queueStorageKeys(queuePrefix, read),
      );
    } else {
      console.warn("[infoOverload] @react-native-async-storage/async-storage not found; identity and unsent events won't survive app restarts");
      storage = new MemoryStorage();
    }
    const trackLinks = config.trackDeepLinks ?? true;
    const c = new RNClient(config, {
      storage,
      platform: native.Platform,
      appState: native.AppState,
      transport: native.transport,
      connectivity: native.defaultConnectivity?.() ?? undefined,
      linking: native.Linking,
      initialURL: trackLinks ? await launchURL(native.Linking) : null,
    });
    client = c;
    for (const fn of pending.splice(0)) fn(c);
    return c;
  }

  function init(config: RNConfigWithStorage): Promise<RNClient> {
    if (client) {
      console.warn("[infoOverload] init() called more than once; returning the existing client");
      return Promise.resolve(client);
    }
    if (!starting) {
      starting = start(config).catch((e) => {
        starting = undefined; // allow a corrected retry; buffered calls stay queued
        throw e;
      });
    }
    return starting;
  }

  function call(fn: (c: RNClient) => void): void {
    if (client) return fn(client);
    if (pending.length < MAX_PENDING) pending.push(fn);
  }

  return {
    init,
    track: (name: string, props?: Props) => call((c) => c.track(name, props)),
    screen: (name: string, props?: Props) => call((c) => c.screen(name, props)),
    trackDeepLink: (url: string, props?: Props) => call((c) => c.trackDeepLink(url, props)),
    identify: (userId: string, traits?: Props) => call((c) => c.identify(userId, traits)),
    setUserProperties: (props: Props) => call((c) => c.setUserProperties(props)),
    group: (type: string, key: string, traits?: Props) => call((c) => c.group(type, key, traits)),
    removeGroup: (type: string) => call((c) => c.removeGroup(type)),
    reset: () => call((c) => c.reset()),
    flush: async (): Promise<void> => {
      const c = client ?? (await starting?.catch(() => undefined));
      await c?.flush();
    },
  };
}
