import { describe, expect, it } from "vitest";
import { detectDevice, detectOS } from "../src/context";

const UA = {
  mac: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0 Safari/537.36",
  windows: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0 Safari/537.36",
  iphone: "Mozilla/5.0 (iPhone; CPU iPhone OS 17_4 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.4 Mobile/15E148 Safari/604.1",
  ipad: "Mozilla/5.0 (iPad; CPU OS 16_6 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/16.6 Mobile/15E148 Safari/604.1",
  androidPhone: "Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0 Mobile Safari/537.36",
  androidTablet: "Mozilla/5.0 (Linux; Android 13; SM-X700) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0 Safari/537.36",
};

describe("detectOS", () => {
  it.each([
    [UA.mac, "macOS 10.15.7"],
    [UA.windows, "Windows 10.0"],
    [UA.iphone, "iOS 17.4"],
    [UA.ipad, "iOS 16.6"],
    [UA.androidPhone, "Android 14"],
    ["", "unknown"],
  ])("%s", (ua, expected) => {
    expect(detectOS(ua)).toBe(expected);
  });
});

describe("detectDevice", () => {
  it.each([
    [UA.mac, "desktop"],
    [UA.iphone, "mobile"],
    [UA.ipad, "tablet"],
    [UA.androidPhone, "mobile"],
    [UA.androidTablet, "tablet"],
  ])("%s", (ua, expected) => {
    expect(detectDevice(ua)).toBe(expected);
  });
});
