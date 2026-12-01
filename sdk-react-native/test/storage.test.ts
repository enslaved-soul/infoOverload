import { describe, expect, it } from "vitest";
import { HydratedStorage } from "../src/storage";
import { FakeAsyncKV } from "./helpers";

describe("HydratedStorage", () => {
  it("loads existing values synchronously after create()", async () => {
    const kv = new FakeAsyncKV(new Map([["a", "1"], ["other", "x"]]));
    const s = await HydratedStorage.create(kv, ["a", "b"]);
    expect(s.getItem("a")).toBe("1");
    expect(s.getItem("b")).toBeNull();
    expect(s.getItem("other")).toBeNull(); // only the SDK's own keys are read
  });

  it("serves writes immediately and persists them in order (last write wins)", async () => {
    const kv = new FakeAsyncKV();
    const s = await HydratedStorage.create(kv, ["k"]);
    s.setItem("k", "1");
    s.setItem("k", "2");
    s.removeItem("k");
    s.setItem("k", "3");
    expect(s.getItem("k")).toBe("3");
    await s.settled();
    expect(kv.data.get("k")).toBe("3");
  });

  it("never throws when the disk fails, and keeps working in memory", async () => {
    const kv = new FakeAsyncKV();
    kv.setItem = async () => { throw new Error("disk full"); };
    kv.getItem = async () => { throw new Error("unreadable"); };
    const s = await HydratedStorage.create(kv, ["k"]);
    expect(s.getItem("k")).toBeNull();
    s.setItem("k", "v");
    await s.settled();
    expect(s.getItem("k")).toBe("v");
  });
});
