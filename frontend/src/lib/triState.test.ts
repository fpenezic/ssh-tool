import { describe, it, expect } from "vitest";
import { decodeBool, encodeBool, triInheritedHint, triOptions } from "./triState";

describe("triState", () => {
  it("keeps inherit, on and off apart both ways", () => {
    for (const v of [undefined, true, false]) expect(decodeBool(encodeBool(v))).toBe(v);
    expect(encodeBool(null)).toBe("");
    expect(triOptions.map((o) => decodeBool(o.value))).toEqual([undefined, true, false]);
  });

  it("says what Inherit amounts to", () => {
    expect(triInheritedHint(true, "Prod")).toBe("inherited from Prod: On");
    expect(triInheritedHint(false)).toBe("default: Off");
  });
});
