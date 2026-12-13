import { BaseClient, STORAGE_KEYS, type Config, type Connectivity, type Props, type Storage, type Transport } from "@infooverload/core";
import { reactNativeContext, type PlatformLike } from "./context";
import { firstTouch, parseDeepLink, parseStored, utmOf, type DeepLink, type LinkingLike } from "./deeplink";

/** Where the SDK keeps a session's source and the device's first one (loaded at start-up with its other keys). */
export const ATTRIBUTION_KEYS = { touch: "infooverload:touch", firstTouch: "infooverload:first_touch" } as const;

type Touch = { session: string; props: Props };
const isProps = (v: unknown): v is Props => !!v && typeof v === "object" && !Array.isArray(v);

export interface AppStateLike {
  currentState: string;
  addEventListener(type: "change", listener: (state: string) => void): { remove(): void };
}

export interface RNConfig extends Config {
  /** Emit `app_opened` (launch and each return from the background) and `app_backgrounded`. Default true. */
  trackAppLifecycle?: boolean;
  /** Device model to report (e.g. from react-native-device-info). Android's model is detected automatically. */
  deviceModel?: string;
  /**
   * Record `deep_link_opened` when a link opens the app (at launch or while it runs), and credit the session to
   * the link's utm_* tags. Default true. `trackDeepLink(url)` works either way.
   */
  trackDeepLinks?: boolean;
  /**
   * Query parameters of deep links to record besides utm_* (e.g. ["ref", "promo"]). Everything else in the
   * query is dropped, because links often carry sign-in or reset tokens.
   */
  deepLinkParams?: string[];
}

export interface RNClientDeps {
  storage: Storage;
  platform: PlatformLike;
  appState: AppStateLike;
  transport?: Transport;
  /** NetInfo-backed connectivity, when @react-native-community/netinfo is installed. */
  connectivity?: Connectivity;
  /** react-native's Linking, to hear about links that open the app while it runs. */
  linking?: LinkingLike;
  /** The link that launched the app (Linking.getInitialURL()), if any. */
  initialURL?: string | null;
}

export class RNClient extends BaseClient {
  private detachLifecycle: () => void = () => {};
  private detachLinks: () => void = () => {};
  private attribution: boolean;
  private keepParams: string[];
  private touch: Touch | null = null;
  private first: Touch | null = null;

  constructor(config: RNConfig, deps: RNClientDeps) {
    // A device that already has an identity was installed before attribution existed: its first source is unknown.
    const existingInstall = deps.storage.getItem(STORAGE_KEYS.anonId) !== null;
    super(config, {
      storage: deps.storage,
      transport: deps.transport,
      connectivity: deps.connectivity,
      context: reactNativeContext(deps.platform, config.appVersion ?? "", config.deviceModel),
    });
    this.attribution = config.attribution !== false;
    this.keepParams = config.deepLinkParams ?? [];
    if (existingInstall && this.storage.getItem(ATTRIBUTION_KEYS.firstTouch) === null) {
      this.saveFirst({ session: "", props: {} });
    }
    const trackLinks = config.trackDeepLinks ?? true;
    // Launched from a link: credit the session before app_opened is recorded, so it carries the source too.
    const launch = trackLinks && deps.initialURL ? parseDeepLink(deps.initialURL, this.keepParams) : null;
    if (launch) this.credit(launch);
    this.attachLifecycle(deps.appState, config.trackAppLifecycle ?? true);
    if (launch) this.recordLink(launch, { cold_start: true });
    if (trackLinks && deps.linking) {
      const sub = deps.linking.addEventListener("url", (e) => {
        const link = parseDeepLink(e?.url, this.keepParams);
        if (link) {
          this.credit(link);
          this.recordLink(link, { cold_start: false });
        }
      });
      this.detachLinks = () => sub.remove();
    }
  }

  /**
   * Records a deep link the SDK can't see by itself: one from a push notification, or a deferred deep link from
   * Branch, AppsFlyer, Firebase or the Play Install Referrer (pass it as a URL, e.g. `"?"+referrer`). Its utm_*
   * tags become the session's source, and the device's first source when it is still the first session.
   */
  trackDeepLink(url: string, props: Props = {}): void {
    const link = parseDeepLink(url, this.keepParams);
    if (!link) {
      this.log("trackDeepLink called without a URL, ignoring");
      return;
    }
    this.credit(link);
    this.recordLink(link, props);
  }

  private recordLink(link: DeepLink, props: Props): void {
    this.enqueue("track", "deep_link_opened", { deep_link: link.link, ...link.params, ...props });
  }

  /** A link with utm_* tags becomes the current session's source. */
  private credit(link: DeepLink): void {
    const utm = utmOf(link.params);
    if (!this.attribution || Object.keys(utm).length === 0) return;
    const session = this.session.touch();
    this.touch = { session, props: utm };
    this.storage.setItem(ATTRIBUTION_KEYS.touch, JSON.stringify(this.touch));
    // Still the device's first session, with no source yet (e.g. a deferred link reported after launch).
    const first = this.loadFirst();
    if (!first || (first.session === session && Object.keys(first.props).length === 0)) {
      this.saveFirst({ session, props: firstTouch(utm) });
    }
  }

  /** The session's source (utm_* of the link that opened it) and the device's first one (initial_*). */
  protected override sessionProps(sessionId: string): Props {
    if (!this.attribution) return {};
    if (this.touch?.session !== sessionId) {
      const stored = parseStored(this.storage.getItem(ATTRIBUTION_KEYS.touch));
      this.touch = { session: sessionId, props: stored?.session === sessionId && isProps(stored.props) ? stored.props : {} };
    }
    let first = this.loadFirst();
    if (!first) first = this.saveFirst({ session: sessionId, props: firstTouch(this.touch.props) });
    return { ...first.props, ...this.touch.props };
  }

  private loadFirst(): Touch | null {
    if (!this.first) {
      const stored = parseStored(this.storage.getItem(ATTRIBUTION_KEYS.firstTouch));
      if (stored && isProps(stored.props)) this.first = { session: typeof stored.session === "string" ? stored.session : "", props: stored.props };
    }
    return this.first;
  }

  private saveFirst(t: Touch): Touch {
    this.first = t;
    this.storage.setItem(ATTRIBUTION_KEYS.firstTouch, JSON.stringify(t));
    return t;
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
    this.detachLinks();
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
