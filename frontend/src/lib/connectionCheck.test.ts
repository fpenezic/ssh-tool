import { describe, expect, it } from "vitest";
import type { CheckStep } from "./api";
import { checkSummary } from "./connectionCheck.svelte";

const s = (kind: CheckStep["kind"], name: string, state: CheckStep["state"]): CheckStep => ({ kind, name, state, address: "", ms: 0 });

describe("checkSummary", () => {
  it("says nothing before the end", () => {
    expect(checkSummary([])).toBeNull();
    expect(checkSummary([s("jump", "b", "ok"), s("target", "t", "running")])).toBeNull();
  });
  it("names the step it stops at", () => {
    expect(checkSummary([s("network", "office", "failed"), s("target", "t", "waiting")])).toEqual({ tone: "err", text: "It stops at the VPN office." });
    expect(checkSummary([s("jump", "b", "failed"), s("target", "t", "waiting")])?.text).toBe("It stops at b.");
  });
  it("does not claim a login where only the screen's port was tried", () => {
    expect(checkSummary([s("network", "v", "ok"), s("target", "t", "open")])).toEqual({ tone: "ok", text: "The screen's port answers. Its password is not tried here." });
  });
  it("tells a missing login from a refused one", () => {
    expect(checkSummary([s("target", "t", "reached")])).toMatchObject({ tone: "warn" });
    expect(checkSummary([s("target", "t", "more")])).toMatchObject({ tone: "warn" });
    expect(checkSummary([s("network", "v", "unused"), s("target", "t", "ok")])).toMatchObject({ tone: "ok" });
  });
});
