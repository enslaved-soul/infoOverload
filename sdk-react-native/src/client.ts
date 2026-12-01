import { BaseClient, type Config, type Connectivity, type Props, type Storage, type Transport } from "@infooverload/core";
import { reactNativeContext, type PlatformLike } from "./context";

export interface AppStateLike {
  currentState: string;
  addEventListener(type: "change", listener: (state: string) => void): { remove(): void };
}

export interface RNConfig extends Config {
  /** Emit `app_opened` (launch and each return from the background) and `app_backgrounded`. Default true. */
  trackAppLifecycle?: boolean;
  /** Device model to report (e.g. from react-native-device-info). Android's model is detected automatically. */
  deviceModel?: string;
}

export interface RNClientDeps {
  storage: Storage;
  platform: PlatformLike;
  appState: AppStateLike;
  transport?: Transport;
  /** NetInfo-backed connectivity, when @react-native-community/netinfo is installed. */
  connectivity?: Connectivity;
}

export class RNClient extends BaseClient {
  private detachLifecycle: () => void = () => {};

  constructor(config: RNConfig, deps: RNClientDeps) {
    super(config, {
      storage: deps.storage,
      transport: deps.transport,
      connectivity: deps.connectivity,
      context: reactNativeContext(deps.platform, config.appVersion ?? "", config.deviceModel),
    });
    this.attachLifecycle(deps.appState, config.trackAppLifecycle ?? true);
  }

  /**
   * Records a screen view. Stored as event `screen_view` with a `screen_name` property so one report
   * can filter or break down by screen.
   */
  screen(name: string, props: Props = {}): void {
    if (!name) {
      this.log("screen called without a name, ignoring");
      return;
    }
    this.enqueue("screen", "screen_view", { screen_name: name, ...props });
  }

  override shutdown(): void {
    this.detachLifecycle();
    super.shutdown();
  }

  /**
   * Mobile apps are frozen or killed shortly after backgrounding, so on the way out we persist the queue
   * (survives a kill) and try one last send. "inactive" (iOS control center, calls) only saves and sends;
   * "background" also records the event.
   */
  private attachLifecycle(appState: AppStateLike, trackLifecycle: boolean): void {
    let backgrounded = false;
    if (trackLifecycle) this.track("app_opened", { from_background: false });

    const sub = appState.addEventListener("change", (state) => {
      if (state === "active") {
        if (backgrounded) {
          backgrounded = false;
          if (trackLifecycle) this.track("app_opened", { from_background: true });
          this.queue.resetBackoff(); // we may have been offline a while; don't wait out the retry timer
          this.queue.checkConnection(); // and don't wait out the probe timer either
          void this.flush();
        }
        return;
      }
      if (state === "background" && !backgrounded) {
        backgrounded = true;
        if (trackLifecycle) this.track("app_backgrounded");
      }
      this.queue.persist();
      void this.flush();
    });
    this.detachLifecycle = () => sub.remove();
  }
}
