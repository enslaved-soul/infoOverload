import { describe, expect, it } from "vitest";
import { reactNativeContext } from "../src/context";

describe("reactNativeContext", () => {
  it("reports Android release and model from Platform.constants", () => {
    const ctx = reactNativeContext({ OS: "android", Version: 34, constants: { Release: "14", Model: "Pixel 8" } }, "2.0.1");
    expect(ctx).toEqual({ platform: "android", app_version: "2.0.1", os_version: "Android 14", device_model: "Pixel 8" });
  });

  it("falls back to the API level when the release string is missing", () => {
    expect(reactNativeContext({ OS: "android", Version: 34 }, "").os_version).toBe("Android API 34");
  });

  it("formats iOS like the web SDK does and distinguishes iPad", () => {
    expect(reactNativeContext({ OS: "ios", Version: "17.4" }, "1").os_version).toBe("iOS 17.4");
    expect(reactNativeContext({ OS: "ios", Version: "17.4", isPad: true }, "1").device_model).toBe("iPad");
    expect(reactNativeContext({ OS: "ios", Version: "17.4" }, "1").device_model).toBe("iPhone");
  });

  it("lets the app supply a device model", () => {
    expect(reactNativeContext({ OS: "ios", Version: "17.4" }, "1", "iPhone15,2").device_model).toBe("iPhone15,2");
  });
});
