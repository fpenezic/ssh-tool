import { describe, expect, it } from "vitest";
import { resolveTargets, targetsOf, targetsText, type TargetLookup } from "./snippetTargets";

const look = (over: Partial<TargetLookup> = {}): TargetLookup => ({
  connection: (id) => ({ c1: "web1", c2: "web2" })[id] ?? null,
  folder: (id) => (id === "f1" ? "Shop" : null),
  entries: (id) => (id === "inv" ? [{ id: "new-row", external_id: "vm/7", name: "vm7" }] : []),
  folderHosts: () => ["c2", "dyn:new-row"],
  ...over,
});

describe("saved servers of a command", () => {
  it("keeps an inventory host by its folder and external id", () => {
    const got = targetsOf(["c1", "dyn:row", "dyn:lost", "c1"], (id) => "n-" + id, (e) => (e === "row" ? { folderId: "inv", external_id: "vm/7" } : null));
    expect(got).toEqual([
      { connection_id: "c1", name: "n-c1" },
      { folder_id: "inv", external_id: "vm/7", name: "n-dyn:row" },
    ]);
  });

  it("finds the host again after a refresh gave it another row", () => {
    expect(resolveTargets([{ folder_id: "inv", external_id: "vm/7", name: "vm7" }], look())).toEqual({ ids: ["dyn:new-row"], missing: [] });
  });

  it("takes what is in a folder now, each server once", () => {
    const got = resolveTargets([{ connection_id: "c2", name: "web2" }, { folder_id: "f1", name: "Shop" }], look());
    expect(got).toEqual({ ids: ["c2", "dyn:new-row"], missing: [] });
  });

  it("names what is gone", () => {
    const got = resolveTargets([
      { connection_id: "x", name: "old1" },
      { folder_id: "inv", external_id: "vm/9", name: "vm9" },
      { folder_id: "f9", name: "Old" },
      { connection_id: "c1", name: "web1" },
    ], look());
    expect(got).toEqual({ ids: ["c1"], missing: ["old1", "vm9", "folder Old"] });
  });

  it("says the servers in one line", () => {
    const c = (name: string) => ({ connection_id: name, name });
    expect(targetsText([c("a"), c("b"), c("c")])).toBe("a, b, c");
    expect(targetsText(["a", "b", "c", "d"].map(c))).toBe("a, b and 2 more");
    expect(targetsText([{ folder_id: "f1", name: "Before" }], () => "Shop")).toBe("all in Shop");
    expect(targetsText([{ folder_id: "f1", name: "Before" }])).toBe("all in Before");
  });
});
