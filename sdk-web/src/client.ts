import { BaseClient, type Config, type Props, type Storage, type Transport } from "@infooverload/core";
import { firstTouch, landingTouch, parseStored } from "./attribution";
import { startAutocapture, type AutocaptureOptions } from "./autocapture";
import { browserConnectivity } from "./connectivity";
import { browserContext, pageProps } from "./context";
import { browserStorage } from "./storage";
import { KEEPALIVE_LIMIT_BYTES, sendBeacon } from "./transport";

export interface WebConfig extends Config {
  /**
   * Records page views, clicks and form submits without tracking code (see AutocaptureOptions). Off by default.
   * Never reads what people type; mark private areas with data-io-ignore.
   */
  autocapture?: AutocaptureOptions;
}

export interface ClientDeps {
  storage?: Storage;
  transport?: Transport;
}

const TOUCH_KEY = "infooverload:touch"; // { session, props }: the current session's source
const FIRST_TOUCH_KEY = "infooverload:first_touch"; // initial_* props, set once per device

export class Client extends BaseClient {
  private detachLifecycle: () => void = () => {};
  private stopAutocapture: () => void = () => {};
  private attribution: boolean | undefined;
  private touch: { session: string; props: Props } | null = null;
  private first: Props | null = null;

  constructor(config: WebConfig, deps: ClientDeps = {}) {
    super(config, {
      storage: deps.storage ?? browserStorage(),
      transport: deps.transport,
      context: browserContext(config.appVersion ?? ""),
      keepaliveLimitBytes: KEEPALIVE_LIMIT_BYTES,
      connectivity: browserConnectivity(),
      probeOpaque: true,
    });
    this.attribution = config.attribution !== false;
    this.attachLifecycle();
    if (config.autocapture) this.stopAutocapture = startAutocapture(this, config.autocapture);
  }

  /** Where this session came from (and the device's first visit), added to each of its events. */
  protected override sessionProps(sessionId: string): Props {
    if (!this.attribution || typeof location === "undefined") return {};
    if (this.touch?.session !== sessionId) {
      const stored = parseStored(this.storage.getItem(TOUCH_KEY));
      if (stored && stored.session === sessionId && stored.props && typeof stored.props === "object") {
        this.touch = { session: sessionId, props: stored.props as Props };
      } else {
        // A new session: it came from the page it starts on.
        const props = landingTouch(location.href, typeof document !== "undefined" ? document.referrer : "");
        this.touch = { session: sessionId, props };
        this.storage.setItem(TOUCH_KEY, JSON.stringify(this.touch));
        if (!this.first && !this.storage.getItem(FIRST_TOUCH_KEY)) {
          this.first = firstTouch(props);
          this.storage.setItem(FIRST_TOUCH_KEY, JSON.stringify(this.first));
        }
      }
    }
    if (!this.first) this.first = parseStored(this.storage.getItem(FIRST_TOUCH_KEY)) ?? {};
    return { ...this.first, ...this.touch.props };
  }

  /** Records a page view; call on every route change in single-page apps. */
  page(name = "page_view", props: Props = {}): void {
    this.enqueue("page", name, { ...pageProps(), ...props });
  }

  override shutdown(): void {
    this.stopAutocapture();
    this.detachLifecycle();
    super.shutdown();
  }

  /** visibilitychange→hidden is the last event reliably fired on mobile; pagehide covers desktop bfcache. */
  private attachLifecycle(): void {
    if (typeof window === "undefined" || typeof document === "undefined") return;

    const onHide = () => {
      // Offline: a beacon would be accepted by the browser and then lost. The events are already stored
      // (or are saved now) and go out when the network is back, on this or a later visit.
      if (this.queue.isOffline || navigator.onLine === false) {
        this.queue.persist();
        return;
      }
      const unsent = this.queue.takeUnsent();
      if (unsent.length === 0) return;
      const failed = new Set(sendBeacon(this.url, unsent));
      this.queue.acknowledge(unsent.filter((e) => !failed.has(e)));
      if (failed.size > 0) this.queue.restore([...failed]);
    };
    const onVisibility = () => {
      if (document.visibilityState === "hidden") onHide();
    };

    document.addEventListener("visibilitychange", onVisibility);
    window.addEventListener("pagehide", onHide);
    this.detachLifecycle = () => {
      document.removeEventListener("visibilitychange", onVisibility);
      window.removeEventListener("pagehide", onHide);
    };
  }
}
