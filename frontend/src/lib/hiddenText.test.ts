import { expect, test } from "vitest";
import { showHidden, showHiddenIn } from "./hiddenText";

test("what shows nothing or turns the text around is written out", () => {
  expect(showHidden("echo \u202Edone")).toBe("echo [U+202E]done");
  expect(showHidden("a\u200Bb\u2066c\uFEFF")).toBe("a[U+200B]b[U+2066]c[U+FEFF]");
  expect(showHidden("a\u00A0b\rc\u001B[31m")).toBe("a[U+00A0]b[U+000D]c[U+001B][31m");
  expect(showHidden("\u{E0041}")).toBe("[U+E0041]");
});

test("ordinary text stays, in any language", () => {
  const s = "ls -la\n\tžćš 日本 \u{1F600} | grep 'x'";
  expect(showHidden(s)).toBe(s);
});

test("every text of a plan", () => {
  expect(showHiddenIn({ a: ["x\u202E"], n: 2, b: { c: "y" }, z: null })).toEqual({ a: ["x[U+202E]"], n: 2, b: { c: "y" }, z: null });
});
