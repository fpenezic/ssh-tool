import { describe, it, expect } from "vitest";
import { forwardBookmarks, replaceBookmark } from "./forwardBookmarks";
import type { PortForward } from "./api";

describe("forwardBookmarks", () => {
  it("lists own bookmarks first and shared ones not already there", () => {
    const f = {
      bookmarks: [{ name: "mine", url: "https://a.example.com", in_tree: true }],
      catalog_bookmarks: [{ name: "same", url: "https://a.example.com" }, { name: "team", url: "https://b.example.com" }],
    } as unknown as PortForward;
    expect(forwardBookmarks(f).map((b) => b.name)).toEqual(["mine", "team"]);
    expect(forwardBookmarks({ bookmarks: [] } as unknown as PortForward)).toEqual([]);
  });
  it("offers a shared URL listed twice once", () => {
    const f = {
      bookmarks: [],
      catalog_bookmarks: [{ name: "one", url: "https://c.example.com" }, { name: "two", url: "https://c.example.com" }],
    } as unknown as PortForward;
    expect(forwardBookmarks(f).map((b) => b.name)).toEqual(["one"]);
  });
});

describe("replaceBookmark", () => {
  const b = (n: string) => ({ name: n, url: `https://${n}.example.com` });
  const now = { name: "b", url: "https://new.example.com" };
  it("finds the edited one after another was removed", () => {
    expect(replaceBookmark([b("b"), b("c")], 1, b("b"), now)).toEqual([now, b("c")]);
  });
  it("keeps the place when two are the same", () => {
    expect(replaceBookmark([b("b"), b("a"), b("b")], 2, b("b"), now)).toEqual([b("b"), b("a"), now]);
  });
  it("says so when it is gone", () => {
    expect(replaceBookmark([b("a"), b("c")], 1, b("b"), now)).toBeNull();
  });
});
