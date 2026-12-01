import { describe, expect, it } from "vitest";
import { SessionManager } from "../src/session";
import { MemoryStorage } from "../src/storage";

describe("SessionManager", () => {
  it("keeps the same session while active", () => {
    const s = new SessionManager(new MemoryStorage(), "s", 1000);
    const id = s.touch(0);
    expect(s.touch(900)).toBe(id);
    expect(s.touch(1800)).toBe(id);
  });

  it("starts a new session after the inactivity timeout", () => {
    const s = new SessionManager(new MemoryStorage(), "s", 1000);
    const id = s.touch(0);
    expect(s.touch(1001)).not.toBe(id);
  });

  it("survives a reload through storage", () => {
    const storage = new MemoryStorage();
    const id = new SessionManager(storage, "s", 1000).touch(0);
    expect(new SessionManager(storage, "s", 1000).touch(500)).toBe(id);
  });

  it("starts a new session after reset", () => {
    const s = new SessionManager(new MemoryStorage(), "s", 1000);
    const id = s.touch(0);
    s.reset();
    expect(s.touch(10)).not.toBe(id);
  });
});
