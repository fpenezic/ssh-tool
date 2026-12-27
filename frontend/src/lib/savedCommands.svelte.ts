// Commands saved together with their servers: snippets with targets. Shown on
// Home and in Ctrl+K; one click runs them in the Run command window.

import { api, type Snippet, type SnippetTarget } from "./api";
import { tree } from "./stores.svelte";
import { fleet, fleetHostName, folderHostIds, folderHostIdsLoaded, unloadedDynamicUnder } from "./fleetStore.svelte";
import { resolveTargets, targetsOf, targetsText } from "./snippetTargets";
import { toast } from "./toast.svelte.ts";
import { errMsg } from "./connectErrors";

class SavedCommands {
  list = $state<Snippet[]>([]);
  private seq = 0;

  async load() {
    const seq = ++this.seq;
    try {
      const all = (await api.snippetsList("")) ?? [];
      if (seq === this.seq) this.list = all.filter((s) => s.targets?.items?.length).sort((a, b) => a.name.localeCompare(b.name));
    } catch (e) {
      console.warn("saved commands:", e);
    }
  }

  /** Opens Run command with the command and its servers as they are now; with
   *  start it runs at once. */
  async open(s: Snippet, start: boolean) {
    const items = s.targets?.items ?? [];
    try {
      // The entries of an inventory folder nobody expanded are not in the tree.
      const whole = items.filter((t) => t.folder_id && !t.external_id && tree.folderById(t.folder_id)).map((t) => t.folder_id!);
      await folderHostIdsLoaded(whole);
      const single = [...new Set(items.filter((t) => t.external_id && tree.folderById(t.folder_id!)).map((t) => t.folder_id!))];
      const unread = () => single.filter((id) => unloadedDynamicUnder(id).includes(id));
      await Promise.all(unread().map((id) => tree.loadDynamicEntries(id)));
      if (unread().length) throw new Error(`The hosts of ${unread().map((id) => tree.folderById(id)?.name ?? "a folder").join(", ")} could not be read`);
    } catch (e) {
      toast.err(`${s.name}: ${errMsg(e)}`);
      return;
    }
    const { ids, missing } = resolveTargets(items, {
      connection: (id) => tree.connectionById(id)?.name ?? null,
      folder: (id) => tree.folderById(id)?.name ?? null,
      entries: (id) => tree.dynamicEntries[id] ?? [],
      folderHosts: folderHostIds,
    });
    if (!ids.length) {
      toast.err(`${s.name}: none of its servers is here any more (${missing.join(", ") || "its folder is empty"})`);
      return;
    }
    fleet.show({ tool: "run", ids, label: s.name, saved: { snippet: s, missing, start } });
  }

  where(s: Snippet): string {
    return targetsText(s.targets?.items ?? [], (id) => tree.folderById(id)?.name ?? null);
  }
}
export const savedCommands = new SavedCommands();

/** The servers of Run command as they are stored with the command. */
export function targetsForIds(ids: string[]): SnippetTarget[] {
  return targetsOf(ids, (id) => fleetHostName(id), (entryId) => {
    for (const [folderId, list] of Object.entries(tree.dynamicEntries)) {
      const e = list.find((x) => x.id === entryId);
      if (e) return { folderId, external_id: e.external_id };
    }
    return null;
  });
}
