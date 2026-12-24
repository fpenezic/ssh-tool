// Opens the form for a host of an ssh config folder (SshConfigHostModal), and
// takes such a host out again.
import { api } from "./api";
import { tree, selection } from "./stores.svelte";
import { showConfirm } from "./confirmModal.svelte.ts";
import { toast } from "./toast.svelte";
import { errMsg } from "./connectErrors";
import { dynRef } from "./jumpRefs";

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
    let behind: string[] = [], unread = ["the ssh config"];
    try {
      const u = await api.sshConfigHostUsers(entry.name);
      behind = u.hosts ?? [];
      unread = u.unread ?? [];
    } catch (e) {
      console.warn("ssh config: jump hosts:", e);
    }
    // Other folders may read the host from the same file, also closed ones. One
    // that stands for a connection there is not listed, and stays reachable.
    const inApp = new Set<string>();
    const fids = Object.keys(tree.dynamicFolders).filter(isSshConfigFolder);
    await Promise.all(fids.filter((f) => !tree.dynamicEntries[f]).map((f) => tree.loadDynamicEntries(f)));
    for (const fid of fids) {
      if (!tree.dynamicEntries[fid]) unread.push(`the folder ${tree.folderById(fid)?.name ?? ""}`);
      if (!tree.dynamicEntries[fid]?.some((e) => e.name === entry.name && ownSshHost(e))) continue;
      const ref = dynRef(fid, entry.name);
      for (const n of tree.jumpReferrers(ref)) inApp.add(n); // hidden catalogs included
      for (const u of tree.bastionMap.get(ref) ?? []) inApp.add(u.label);
    }
    const ok = await showConfirm({
      title: `Remove ${entry.name} from the ssh config?`,
      message:
        `It goes from the file, so ssh in a terminal no longer knows ${entry.name} either.` +
        (behind.length ? `\n\nJump host for: ${behind.join(", ")}. They will look for a machine of that name instead.` : "") +
        (inApp.size ? `\n\nJump host in the app for: ${[...inApp].join(", ")}. A jump host picked from this folder stops working there.` : "") +
        (unread.length ? `\n\nCould not check ${unread.join(", ")} for hosts that use it as a jump host.` : ""),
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
