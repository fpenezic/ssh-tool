// "Link to connection...": an inventory host stands for a connection that
// already exists (internal/store/dyn_links.go). The modal picks the
// connection; the same address is offered first.

import { api } from "./api";
import { tree, view } from "./stores.svelte";
import { toast } from "./toast.svelte.ts";
import { errMsg } from "./connectErrors";

interface LinkTarget {
  folderId: string;
  entryId: string;
  name: string;
  hostname: string;
}

class LinkModalStore {
  pending = $state<LinkTarget | null>(null);

  open(t: LinkTarget) {
    this.pending = t;
  }

  cancel() {
    this.pending = null;
  }

  async link(connectionId: string) {
    const t = this.pending;
    if (!t || !connectionId) return;
    this.pending = null;
    try {
      await api.dynamicEntryLink(t.folderId, t.entryId, connectionId);
      await tree.loadDynamicEntries(t.folderId);
      // The host row is gone: show the connection that stands for it.
      await view.reveal("connection", connectionId);
      const c = tree.connectionById(connectionId);
      toast.ok(`${t.name} now stands for ${c?.name ?? "the connection"}; it is no longer listed in its inventory folder.`);
    } catch (e) {
      toast.err(`Link failed: ${errMsg(e)}`);
    }
  }
}

export const linkModal = new LinkModalStore();

/** Drop the link that names this connection; the host is listed again
 *  after its folder refreshes. */
export async function unlinkConnection(connectionId: string) {
  try {
    const folderId = await api.dynamicEntryUnlink(connectionId);
    await tree.loadDynLinks();
    toast.ok("Unlinked; the inventory host is listed again after the refresh.");
    void tree.loadDynamicEntries(folderId);
  } catch (e) {
    toast.err(`Unlink failed: ${errMsg(e)}`);
  }
}
