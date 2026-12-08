import { describe, it, expect, vi } from "vitest";

const h = vi.hoisted(() => ({
  folders: {
    root: { id: "root", parent_id: null, catalog_id: "k", remote_uuid: null },
    cat: { id: "cat", parent_id: "root", catalog_id: "k", remote_uuid: "u1" },
    mine: { id: "mine", parent_id: null },
    inner: { id: "inner", parent_id: "mine" },
    dyn: { id: "dyn", parent_id: null },
  } as Record<string, { id: string; parent_id: string | null; catalog_id?: string; remote_uuid?: string | null }>,
  conns: {
    top: { id: "top", folder_id: null },
    nested: { id: "nested", folder_id: "mine" },
    catconn: { id: "catconn", folder_id: "cat", catalog_id: "k", remote_uuid: "u2" },
    indyn: { id: "indyn", folder_id: "dyn" },
  } as Record<string, { id: string; folder_id: string | null; catalog_id?: string; remote_uuid?: string }>,
}));

vi.mock("./api", () => ({ api: {} }));
vi.mock("./toast.svelte.ts", () => ({ toast: { info: vi.fn(), err: vi.fn() } }));
vi.mock("./stores.svelte", () => ({
  tree: {
    folderById: (id: string) => h.folders[id],
    connectionById: (id: string) => h.conns[id],
    isDynamic: (id: string) => id === "dyn",
  },
}));

import { isInvalidDrop } from "./treeDnd";

describe("placing a catalog root", () => {
  const drop = (kind: "folder" | "connection", id: string, intent: "before" | "after" | "inside") =>
    !isInvalidDrop("folder", "root", kind, id, intent);

  it("goes beside top-level rows and into local folders", () => {
    expect(drop("folder", "mine", "before")).toBe(true);
    expect(drop("folder", "mine", "inside")).toBe(true);
    expect(drop("folder", "inner", "after")).toBe(true);
    expect(drop("connection", "top", "after")).toBe(true);
    expect(drop("connection", "nested", "before")).toBe(true);
  });

  it("never goes into or beside catalog or inventory rows", () => {
    expect(drop("folder", "root", "inside")).toBe(false);
    expect(drop("folder", "cat", "inside")).toBe(false);
    expect(drop("folder", "cat", "before")).toBe(false);
    expect(drop("connection", "catconn", "after")).toBe(false);
    expect(drop("folder", "dyn", "inside")).toBe(false);
    expect(drop("connection", "indyn", "before")).toBe(false);
  });

  it("leaves other catalog rows where they are", () => {
    expect(isInvalidDrop("folder", "cat", "folder", "mine", "before")).toBe(true);
  });
});
