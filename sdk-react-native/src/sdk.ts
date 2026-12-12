import { MemoryStorage, queueStorageKeys, STORAGE_KEYS, type Connectivity, type Props, type Transport } from "@infooverload/core";
import { RNClient, type AppStateLike, type RNConfig } from "./client";
import type { PlatformLike } from "./context";
import { HydratedStorage, type AsyncKV } from "./storage";

export interface NativeModules {
  Platform: PlatformLike;
  AppState: AppStateLike;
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
      storage = await HydratedStorage.create(kv, [...Object.values(rest), ...queueStorageKeys(queuePrefix, () => null)], (read) =>
        queueStorageKeys(queuePrefix, read),
      );
    } else {
      console.warn("[infoOverload] @react-native-async-storage/async-storage not found; identity and unsent events won't survive app restarts");
      storage = new MemoryStorage();
    }
    const c = new RNClient(config, {
      storage,
      platform: native.Platform,
      appState: native.AppState,
      transport: native.transport,
      connectivity: native.defaultConnectivity?.() ?? undefined,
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
    identify: (userId: string, traits?: Props) => call((c) => c.identify(userId, traits)),
    setUserProperties: (props: Props) => call((c) => c.setUserProperties(props)),
    reset: () => call((c) => c.reset()),
    flush: async (): Promise<void> => {
      const c = client ?? (await starting?.catch(() => undefined));
      await c?.flush();
    },
  };
}
