// Bookmarks the user pinned to the connection tree (ProxyBookmark.in_tree),
// grouped by connection, plus the open flow shared with the quick palette.
//
// The list is fetched in one IPC (forwardsListAll) when the tree loads and
// after the forwards editor saves; nothing polls.

import { askOpen } from "./askOpen";
import { api, type PortForward, type ProxyBookmark } from "./api";
import { isSshTab, sessions, paneTabs, tree } from "./stores.svelte";
import { collapsedBookmarks } from "./treeState.svelte";
import { toast } from "./toast.svelte.ts";
import { showConfirm } from "./confirmModal.svelte.ts";
import { errMsg } from "./connectErrors";
import { connectionActions, withTakeover } from "./connectionActions.svelte";
import { dynOwner, ownerSelected } from "./treeSessions.svelte";

export interface TreeBookmark {
  /** Stable row key: forward id + index in its bookmark list. */
  key: string;
  spec: PortForward;
  bm: ProxyBookmark;
}

class TreeBookmarks {
  byConn = $state<Map<string, TreeBookmark[]>>(new Map());
  /** Row last clicked; drawn as selected while its connection is. */
  selected = $state<{ key: string; connId: string } | null>(null);

  async refresh() {
    let all: PortForward[] = [];
    try {
      all = (await api.forwardsListAll()) ?? [];
    } catch (e) {
      console.warn("tree bookmarks load:", e);
      return;
    }
    const m = new Map<string, TreeBookmark[]>();
    for (const spec of all) {
      (spec.bookmarks ?? []).forEach((bm, i) => {
        if (!bm.in_tree) return;
        const list = m.get(spec.connection_id) ?? [];
        list.push({ key: `${spec.id}:${i}`, spec, bm });
        m.set(spec.connection_id, list);
      });
    }
    this.byConn = m;
    await collapsedBookmarks.load();
    collapsedBookmarks.prune(new Set(m.keys()));
  }

  of(connId: string): TreeBookmark[] {
    return this.byConn.get(connId) ?? [];
  }

  /** A bookmark row under connId (a connection or an inventory host) holds
   *  the selection, so the owner row itself should not look selected. */
  selectedUnder(connId: string): boolean {
    return this.selected?.connId === connId && ownerSelected(connId);
  }

  isSelected(b: TreeBookmark): boolean {
    return this.selected?.key === b.key && this.selectedUnder(b.spec.connection_id);
  }

  /** Hide one bookmark from the tree (it stays on the forward). */
  async hide(b: TreeBookmark) {
    const idx = Number(b.key.slice(b.spec.id.length + 1));
    const updated = (b.spec.bookmarks ?? []).map((bm, i) => {
      if (i !== idx) return bm;
      const { in_tree: _, ...rest } = bm;
      return rest;
    });
    try {
      await api.forwardsSetBookmarks(b.spec.id, updated);
    } catch (e) {
      toast.err(`Hide bookmark failed: ${errMsg(e)}`);
    }
    await this.refresh();
  }
}

export const treeBookmarks = new TreeBookmarks();

// connectOwner opens a session with a visible tab for the owner of a
// forward: a saved connection, or an inventory host ("dyn:<entry id>",
// through the dynamic connect path with its take-over offer). Null when the
// user declined the take-over; throws on a failed connect. Tracked in the
// store, so the Connect button and the tree row show the attempt and its
// stages (VPN dial, handshake) like any other connect.
export async function connectOwner(connectionId: string): Promise<string | null> {
  let host = dynOwner(connectionId);
  if (connectionId.startsWith("dyn:")) {
    if (!host) {
      // Inventory folders load their hosts lazily (on expand, or when
      // Ctrl+K opens): a forward listed before them is not a missing host.
      await Promise.all(Object.keys(tree.dynamicFolders)
        .filter((id) => !tree.dynamicEntries[id])
        .map((id) => tree.loadDynamicEntries(id)));
      host = dynOwner(connectionId);
    }
    if (!host) throw new Error("The host is no longer in the inventory - refresh the folder.");
    const off = tree.sessionDisabledHint(connectionId, host.name);
    if (off) throw new Error(off);
    // As every other connect to an inventory host: a stopped one asks.
    if (host.status === "stopped") {
      const ok = await showConfirm({
        title: "Host is stopped",
        message: `${host.name} is stopped in the provider.\n\nConnect anyway? ` +
          `(useful if the VM is reachable on another address or the status is stale.)`,
        okLabel: "Connect",
      });
      if (!ok) return null;
    }
  }
  const c = host ? null : tree.connectionById(connectionId);
  if (!host && !c) throw new Error("Connection not found.");
  const name = host?.name ?? c!.name;
  const hostname = host?.hostname ?? c!.hostname;
  if (!(await askOpen([connectionId]))) return null;
  const untrack = connectionActions.trackConnect(connectionId);
  try {
    let sid: string;
    if (host) {
      connectionActions.clearConnectError(connectionId);
      const res = await withTakeover(() => api.sshConnectDynamic(host.folderId, host.entryId));
      if (!res.ok && res.cancelled) return null;
      if (!res.ok) {
        connectionActions.recordConnectError(connectionId, res.error);
        throw res.error;
      }
      sid = res.value.session_id;
    } else {
      sid = (await api.sshConnect(connectionId)).session_id;
    }
    sessions.add({ sessionId: sid, connectionId, name, hostname, status: "connected" });
    paneTabs.addTab(sid, name);
    return sid;
  } finally {
    untrack();
  }
}

// sessionFor returns a live session id for the connection or inventory
// host, opening one (with a visible tab) when nothing is connected yet.
// Null on failure, already surfaced as a toast, or a declined take-over.
export async function sessionFor(connectionId: string): Promise<string | null> {
  const live = sessions.tabs
    .filter((t) => t.connectionId === connectionId && t.status === "connected" && isSshTab(t))
    .at(-1);
  if (live) return live.sessionId;
  try {
    return await connectOwner(connectionId);
  } catch (e) {
    toast.err(`Connect failed: ${errMsg(e)}`);
    return null;
  }
}

// openBookmark starts the forward when it is not listening (connecting
// first if needed) and opens the URL the way the forward's browser mode
// says. `running` skips the status round-trip when the caller knows.
export async function openBookmark(spec: PortForward, bm: ProxyBookmark, running?: boolean) {
  try {
    if (running === undefined) {
      const live = (await api.forwardsActive("")) ?? [];
      running = live.some((f) => f.id === spec.id && f.state === "listening");
    }
    if (!running) {
      const sid = await sessionFor(spec.connection_id);
      if (!sid) return;
      await api.forwardsStart(spec.id, sid);
    }
    await api.sshLaunchBrowser(spec.id, bm.url);
  } catch (e) {
    toast.err(`Open bookmark failed: ${errMsg(e)}`);
  }
}
