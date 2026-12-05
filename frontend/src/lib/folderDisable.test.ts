import { describe, it, expect, vi, beforeEach } from "vitest";

vi.mock("./api", () => ({ api: {} }));
vi.mock("./wailsRuntime", () => ({ EventsOn: () => () => {} }));

import { api } from "./api";
import { tree } from "./stores.svelte";
import { connectionActions } from "./connectionActions.svelte";

// Enabling folders together: parents go first and a child's own flag is
// worked out from the updates that actually landed.
const f = (id: string, parent: string | null, disabled?: boolean) =>
  ({ id, parent_id: parent, name: id, settings: disabled == null ? {} : { disabled } }) as never;

describe("setFoldersDisabled enable", () => {
  let writes: Array<{ id: string; disabled: boolean | undefined }>;
  let failOn: Set<string>;

  beforeEach(() => {
    writes = [];
    failOn = new Set();
    const a = api as unknown as Record<string, unknown>;
    a.foldersUpdate = async (u: { id: string; settings: { disabled?: boolean } }) => {
      if (failOn.has(u.id)) throw new Error("boom");
      writes.push({ id: u.id, disabled: u.settings.disabled });
    };
    (tree as unknown as { load: () => Promise<void> }).load = async () => {};
    // A disabled, and its child B disabled on its own too. folderById
    // reads the full folder list, which load() normally fills.
    (tree as unknown as { allFolders: unknown[] }).allFolders = [f("A", null, true), f("B", "A", true)];
  });

  it("drops the child's flag when the parent is enabled with it", async () => {
    await connectionActions.setFoldersDisabled(["B", "A"], false);
    expect(writes).toEqual([
      { id: "A", disabled: undefined },
      { id: "B", disabled: undefined },
    ]);
  });

  it("keeps the child enabled with false when the parent's update fails", async () => {
    failOn.add("A");
    await connectionActions.setFoldersDisabled(["B", "A"], false);
    expect(writes).toEqual([{ id: "B", disabled: false }]);
  });
});
