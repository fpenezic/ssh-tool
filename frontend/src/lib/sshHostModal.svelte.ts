// Opens the form for a host of an ssh config folder (SshConfigHostModal), and
// takes such a host out again.
import { api } from "./api";
import { tree, selection } from "./stores.svelte";
import { showConfirm } from "./confirmModal.svelte.ts";
import { toast } from "./toast.svelte";
import { errMsg } from "./connectErrors";

// What the backend put on the row: written by the app, so it can be changed.
export function ownSshHost(entry: { raw?: any } | null | undefined): boolean {
  return entry?.raw?.ssh_config?.own === true;
}

export function isSshConfigFolder(folderId: string): boolean {
  return tree.dynamicFolders[folderId]?.provider === "ssh_config";
}

class SshHostModal {
  // name: the host to change, "" for a new one.
  pending = $state<{ folderId: string; name: string } | null>(null);

  add(folderId: string) { this.pending = { folderId, name: "" }; }
  edit(folderId: string, name: string) { this.pending = { folderId, name }; }
  close() { this.pending = null; }

  async remove(folderId: string, entry: { id: string; name: string }) {
    // The file is one for all folders on an ssh config.
    const folders = Object.keys(tree.dynamicFolders).filter(isSshConfigFolder);
    await Promise.all(folders.filter((f) => !tree.dynamicEntries[f]).map((f) => tree.loadDynamicEntries(f)));
    const behind = [...new Set(folders.flatMap((f) => tree.dynamicEntries[f] ?? [])
      .filter((e) => (e.raw as any)?.ssh_config?.jumps?.some((j: any) => j.alias === entry.name))
      .map((e) => e.name))];
    const ok = await showConfirm({
      title: `Remove ${entry.name} from the ssh config?`,
      message:
        `It goes from the file, so ssh in a terminal no longer knows ${entry.name} either.` +
        (behind.length ? `\n\nJump host for: ${behind.join(", ")}. They will look for a machine of that name instead.` : ""),
      okLabel: "Remove",
      danger: true,
    });
    if (!ok) return;
    try {
      await api.sshConfigHostRemove(folderId, entry.name);
      const cur = selection.current;
      if (cur.kind === "dynamicEntry" && cur.entryId === entry.id) selection.select({ kind: "folder", id: folderId });
      toast.ok(`${entry.name} removed`);
    } catch (e) {
      toast.err("Could not remove: " + errMsg(e));
    }
  }
}

export const sshHostModal = new SshHostModal();
