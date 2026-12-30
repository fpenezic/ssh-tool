import { describe, expect, it } from "vitest";
import { shellNameOf, shellReachInherited } from "./shellReach";

const f = (name: string, settings: object) => ({ name, settings }) as never;

describe("shellReachInherited", () => {
  it("is on unless something says otherwise", () => {
    expect(shellReachInherited(undefined, [])).toEqual({ value: true });
    expect(shellReachInherited(undefined, [f("in", {}), f("out", { shell_ssh: false })])).toEqual({ value: false, from: "out" });
  });
  it("takes a nearer Sensitive for a no", () => {
    expect(shellReachInherited(undefined, [f("prod", { sensitive: true }), f("all", { shell_ssh: true })]).value).toBe(false);
    expect(shellReachInherited(undefined, [f("prod", { sensitive: true, shell_ssh: true })]).value).toBe(true);
    expect(shellReachInherited(true, [f("all", { shell_ssh: true })])).toEqual({ value: false, from: "Sensitive" });
  });
  it("an opt-out of Sensitive counts for the folders above", () => {
    expect(shellReachInherited(false, [f("prod", { sensitive: true })]).value).toBe(true);
    expect(shellReachInherited(undefined, [f("test", { sensitive: false }), f("prod", { sensitive: true })]).value).toBe(true);
  });
});

describe("shellNameOf", () => {
  it("is what the shell calls a host", () => {
    for (const [name, want] of [["Web 1", "web-1"], ["web-1", "web-1"], ["db (prod)", "db-prod"], ["a.example.com", "a.example.com"], ["\u010dvor_1", "\u010dvor_1"], ["()", ""]]) {
      expect(shellNameOf(name)).toBe(want);
    }
  });
});
