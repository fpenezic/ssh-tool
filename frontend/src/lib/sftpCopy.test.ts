import { describe, expect, it, vi } from "vitest";
import type { SftpEntry } from "./api";
import { clashQuestion, copyClash, itemsLabel, startCopy } from "./sftpCopy";

const mock = vi.hoisted(() => ({ ignoresCase: true, asked: 0, message: "" }));
const start = vi.hoisted(() => vi.fn(async (..._: unknown[]) => "t1"));
vi.mock("./api", () => ({ api: {
  sftpList: async () => ({ path: "/srv", entries: [{ name: "README.md", is_dir: false, is_link: false }] }),
  sftpStat: async (_: string, p: string) => { if (!mock.ignoresCase) throw new Error("not there"); return { path: p }; },
  sftpStartCopy: start,
} }));
vi.mock("./confirmModal.svelte.ts", () => ({ showConfirm: async (o: { message: string }) => { mock.asked++; mock.message = o.message; return true; } }));

const e = (name: string, is_dir = false, is_link = false) => ({ name, is_dir, is_link }) as SftpEntry;

describe("copyClash", () => {
  it("sorts what is met by what happens to it", () => {
    const c = copyClash([e("a"), e("d", true), e("x"), e("y", true), e("new")], [e("a"), e("d", true), e("x", true), e("y"), e("other")]);
    expect(c).toEqual({ files: ["a"], folders: ["d"], links: [], blocked: ["x", "y"] });
  });
  it("does not block on a link, whose target only the server knows", () => {
    const c = copyClash([e("cur", false, true)], [e("cur", false, true)]);
    expect(c).toEqual({ files: [], folders: [], links: ["cur"], blocked: [] });
    expect(clashQuestion(c)).toContain("A link to a folder is followed");
  });
});

describe("clashQuestion", () => {
  it("is empty when nothing is met", () => {
    expect(clashQuestion(copyClash([e("a")], [e("b")]))).toBe("");
  });
  it("says replaced for files and merged for folders", () => {
    const q = clashQuestion({ files: ["a", "b"], folders: ["d"], links: [], blocked: [] });
    expect(q).toContain("These files are there already and will be replaced:\n\na\nb");
    expect(q).toContain("This folder is there already. Files with the same name in it will be replaced, the others stay");
  });
  it("does not list hundreds", () => {
    const q = clashQuestion({ files: Array.from({ length: 13 }, (_, i) => `f${i}`), folders: [], links: [], blocked: [] });
    expect(q).toContain("f9\nand 3 more");
    expect(q).not.toContain("f10");
  });
});

it("itemsLabel", () => {
  expect([itemsLabel([e("a")]), itemsLabel([e("d", true)]), itemsLabel([e("a"), e("b")])]).toEqual(["a", "d/", "2 items"]);
});

it("asks about a name in other letters only where the server takes it for the same", async () => {
  await startCopy("a", [e("Readme.md")], "b", "/srv", "mac");
  expect([mock.asked, start.mock.calls[0][4]]).toEqual([1, ["Readme.md"]]);
  await expect(startCopy("a", [e("README.md"), e("Readme.md")], "b", "/srv", "mac")).rejects.toThrow("for one name");
  mock.ignoresCase = false;
  await startCopy("a", [e("Readme.md")], "b", "/srv", "linux");
  expect([mock.asked, start.mock.calls[1][4]]).toEqual([1, []]);
});

it("the question says which of two servers of one name", async () => {
  await startCopy("a", [e("README.md")], "b", "/srv", "web", "Customer B / Production");
  expect(mock.message.split("\n").slice(0, 2)).toEqual(["Customer B / Production / web", "/srv"]);
  await startCopy("a", [e("README.md")], "b", "/srv", "web");
  expect(mock.message.split("\n")[0]).toBe("/srv");
});
