import { Client } from "./client";
import type { Config, Props } from "@infooverload/core";

export { Client } from "./client";
export { EventQueue, MemoryStorage } from "@infooverload/core";
export type { Config, EventContext, EventPayload, EventType, Props, SendResult, Storage, Transport } from "@infooverload/core";

let instance: Client | undefined;

function client(): Client | undefined {
  if (!instance) console.warn("[infoOverload] call init() before tracking events");
  return instance;
}

export function init(config: Config): Client {
  if (instance) {
    console.warn("[infoOverload] init() called more than once; returning the existing client");
    return instance;
  }
  instance = new Client(config);
  return instance;
}

export function track(eventName: string, props?: Props): void {
  client()?.track(eventName, props);
}

export function page(name?: string, props?: Props): void {
  client()?.page(name, props);
}

export function identify(userId: string, traits?: Props): void {
  client()?.identify(userId, traits);
}

export function setUserProperties(props: Props): void {
  client()?.setUserProperties(props);
}

export function reset(): void {
  client()?.reset();
}

export function flush(): Promise<void> {
  return client()?.flush() ?? Promise.resolve();
}
