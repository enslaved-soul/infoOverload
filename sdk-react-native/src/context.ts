import type { EventContext } from "@infooverload/core";

/** The subset of react-native's Platform that we read. */
export interface PlatformLike {
  OS: string;
  Version: string | number;
  isPad?: boolean;
  constants?: Record<string, unknown>;
}

const str = (v: unknown): string => (typeof v === "string" || typeof v === "number" ? String(v) : "");

/**
 * Same shape as the web SDK's context so "platform", "os_version" etc. can be filtered and broken down
 * across web, iOS and Android. React Native exposes the Android model and OS release but not the iOS
 * model name; pass `deviceModel` (e.g. from react-native-device-info) to fill it in.
 */
export function reactNativeContext(platform: PlatformLike, appVersion: string, deviceModel?: string): EventContext {
  const c = platform.constants ?? {};
  let osVersion: string;
  let model: string;

  if (platform.OS === "android") {
    const release = str(c.Release);
    osVersion = release ? `Android ${release}` : `Android API ${platform.Version}`;
    model = deviceModel || str(c.Model) || "android";
  } else if (platform.OS === "ios") {
    osVersion = `iOS ${platform.Version}`;
    model = deviceModel || (platform.isPad ? "iPad" : "iPhone");
  } else {
    osVersion = `${platform.OS} ${platform.Version}`;
    model = deviceModel || "unknown";
  }

  return { platform: platform.OS, app_version: appVersion, os_version: osVersion, device_model: model };
}
