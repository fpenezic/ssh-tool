import { describe, expect, it } from "vitest";
import { firstEmptyHop, isEmptyHop } from "./jumpChain";

describe("jump chain empty hops", () => {
  it("knows an empty hop", () => {
    expect(isEmptyHop({ hostname: "" })).toBe(true);
    expect(isEmptyHop({ hostname: "  " })).toBe(true);
    expect(isEmptyHop({ hostname: "", connection_id: "" })).toBe(true);
    expect(isEmptyHop({ hostname: "", connection_id: "c1" })).toBe(false);
    expect(isEmptyHop({ hostname: "bastion.example.com" })).toBe(false);
  });
  it("finds the first empty hop", () => {
    expect(firstEmptyHop(undefined)).toBe(0);
    expect(firstEmptyHop({ kind: "none" })).toBe(0);
    expect(firstEmptyHop({ kind: "chain", chain: { hostname: "a", via: { hostname: "" } } })).toBe(2);
    expect(firstEmptyHop({ kind: "chain", chain: { hostname: "a", via: { hostname: "", connection_id: "c" } } })).toBe(0);
  });
});
