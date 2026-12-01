import { BaseClient, type Config, type Props, type Storage, type Transport } from "@infooverload/core";
import { browserConnectivity } from "./connectivity";
import { browserContext, pageProps } from "./context";
import { browserStorage } from "./storage";
import { KEEPALIVE_LIMIT_BYTES, sendBeacon } from "./transport";

export interface ClientDeps {
  storage?: Storage;
  transport?: Transport;
}

export class Client extends BaseClient {
  private detachLifecycle: () => void = () => {};

  constructor(config: Config, deps: ClientDeps = {}) {
    super(config, {
      storage: deps.storage ?? browserStorage(),
      transport: deps.transport,
      context: browserContext(config.appVersion ?? ""),
      keepaliveLimitBytes: KEEPALIVE_LIMIT_BYTES,
      connectivity: browserConnectivity(),
      probeOpaque: true,
    });
    this.attachLifecycle();
  }

  /** Records a page view; call on every route change in single-page apps. */
  page(name = "page_view", props: Props = {}): void {
    this.enqueue("page", name, { ...pageProps(), ...props });
  }

  override shutdown(): void {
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
