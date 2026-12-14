import { AppState, Linking, Platform } from "react-native";
import { netInfoConnectivity, type NetInfoLike } from "./connectivity";
import { createSDK } from "./sdk";
import type { AsyncKV } from "./storage";

const sdk = createSDK({
  Platform,
  AppState,
  Linking,
  defaultConnectivity: () => {
    try {
      const mod = require("@react-native-community/netinfo") as { default?: NetInfoLike } & NetInfoLike;
      return netInfoConnectivity(mod.default ?? mod);
    } catch {
      return null; // optional: without it, outages are detected by failed sends and the periodic probe
    }
  },
  defaultStorage: () => {
    try {
      const mod = require("@react-native-async-storage/async-storage") as { default?: AsyncKV } & AsyncKV;
      return mod.default ?? mod;
    } catch {
      return null;
    }
  },
});

export const { init, track, screen, trackDeepLink, identify, setUserProperties, group, removeGroup, reset, flush } = sdk;

export { RNClient } from "./client";
export type { RNConfig } from "./client";
export type { RNConfigWithStorage } from "./sdk";
export { parseDeepLink } from "./deeplink";
export type { AsyncKV } from "./storage";
export type { EventContext, EventPayload, Props } from "@infooverload/core";
