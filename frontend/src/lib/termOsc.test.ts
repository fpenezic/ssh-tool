import { describe, it, expect } from "vitest";
import { parseOsc9, parseOsc777, cleanText, parseTitleMark } from "./termOsc";

describe("parseOsc9", () => {
  it("reads every ConEmu progress state", () => {
    expect(parseOsc9("4;0")).toEqual({ kind: "progress", state: "none", pct: null });
    expect(parseOsc9("4;1;42")).toEqual({ kind: "progress", state: "normal", pct: 42 });
    expect(parseOsc9("4;2;10")).toEqual({ kind: "progress", state: "error", pct: 10 });
    expect(parseOsc9("4;3")).toEqual({ kind: "progress", state: "busy", pct: null });
    expect(parseOsc9("4;4;50")).toEqual({ kind: "progress", state: "paused", pct: 50 });
  });

  it("keeps an omitted percentage apart from an explicit zero", () => {
    expect(parseOsc9("4;4")).toMatchObject({ state: "paused", pct: null });
    expect(parseOsc9("4;4;")).toMatchObject({ state: "paused", pct: null });
    expect(parseOsc9("4;4;0")).toMatchObject({ state: "paused", pct: 0 });
  });

  it("clamps the percentage", () => {
    expect(parseOsc9("4;1;250")).toMatchObject({ pct: 100 });
    expect(parseOsc9("4;1;-5")).toMatchObject({ pct: 0 });
    expect(parseOsc9("4;1;x")).toMatchObject({ pct: 0 });
  });

  it("ignores unknown states and other ConEmu subcommands", () => {
    expect(parseOsc9("4;7")).toEqual({ kind: "ignore" });
    expect(parseOsc9("4;")).toEqual({ kind: "ignore" });
    expect(parseOsc9("9;/home/user")).toEqual({ kind: "ignore" });
    expect(parseOsc9("1;500")).toEqual({ kind: "ignore" });
  });

  it("treats anything else as iTerm2 notification text", () => {
    expect(parseOsc9("Build finished")).toEqual({ kind: "notify", title: "", body: "Build finished" });
    expect(parseOsc9("4 tests failed")).toEqual({ kind: "notify", title: "", body: "4 tests failed" });
    expect(parseOsc9("42")).toEqual({ kind: "notify", title: "", body: "42" });
    expect(parseOsc9("")).toEqual({ kind: "ignore" });
  });
});

describe("parseOsc777", () => {
  it("reads notify;title;body and keeps semicolons in the body", () => {
    expect(parseOsc777("notify;Claude;needs input; again")).toEqual({
      kind: "notify", title: "Claude", body: "needs input; again",
    });
  });

  it("ignores other commands and empty notifications", () => {
    expect(parseOsc777("preexec")).toEqual({ kind: "ignore" });
    expect(parseOsc777("notify;;")).toEqual({ kind: "ignore" });
  });
});

describe("cleanText", () => {
  it("strips control characters and caps the length", () => {
    expect(cleanText("a\x1b[31mb\x07c")).toBe("a [31mb c");
    expect(cleanText("x".repeat(500))).toHaveLength(200);
  });
});

describe("parseTitleMark", () => {
  it("reads Claude Code's working and resting marks", () => {
    expect(parseTitleMark("\u25D0 my-project")).toBe("busy");
    expect(parseTitleMark("\u25D1 my-project")).toBe("busy");
    expect(parseTitleMark("\u2733 my-project")).toBe("idle");
    expect(parseTitleMark("\u2733\uFE0F my-project")).toBe("idle");
    expect(parseTitleMark("\u2733")).toBe("idle");
  });

  it("ignores other titles and the ASCII fallbacks", () => {
    expect(parseTitleMark("user@host: ~")).toBeNull();
    expect(parseTitleMark("> my-project")).toBeNull();
    expect(parseTitleMark("* my-project")).toBeNull();
    expect(parseTitleMark("\u25D0abc")).toBeNull();
    expect(parseTitleMark("")).toBeNull();
  });
});
