// The session rows listed under their connection in the tree: persistent
// (tmux) ones and plain launchers. Rows come from one IPC; the state of the
// persistent ones on the server is asked only when
// something here changed (a session of that connection came or went, or the
// user acted on a row) - never polled.

import { askOpen } from "./askOpen";
import { api, type TerminalSession, type TerminalSessionInput, type TerminalSessionsStatus, type TerminalSessionStateName } from "./api";
import { selection, sessions, paneTabs, tree, view } from "./stores.svelte";
import { collapsedSessions } from "./treeState.svelte";
import { toast } from "./toast.svelte.ts";
import { showPrompt } from "./promptModal.svelte.ts";
import { showConfirm } from "./confirmModal.svelte.ts";
import { errMsg } from "./connectErrors";
import { confirmLeave, hasUnsaved } from "./unsaved.svelte.ts";
import { connectionActions, withTakeover } from "./connectionActions.svelte";

export type SessionRowState = TerminalSessionStateName | "unknown";

// Rows hang from a saved connection (its id) or from an inventory host
// ("dyn:<entry id>", the key the dynamic connect path uses). The helpers
// below do what differs between the two owners.

/** The inventory host behind a "dyn:<entry id>" owner, as listed now. */
export function dynOwner(connId: string): { folderId: string; entryId: string; name: string; hostname: string; status: string } | null {
  if (!connId.startsWith("dyn:")) return null;
  const entryId = connId.slice(4);
  for (const [folderId, list] of Object.entries(tree.dynamicEntries)) {
    const e = list.find((x) => x.id === entryId);
    if (e) return { folderId, entryId, name: e.name, hostname: e.hostname, status: e.status };
  }
  return null;
}

/** The owner's name: the connection's or the inventory host's. */
export function ownerName(connId: string): string {
  return dynOwner(connId)?.name ?? tree.connectionById(connId)?.name ?? "";
}

/** Select the owner row (the connection, or the inventory host). */
export function selectOwner(connId: string): Promise<boolean> {
  const d = dynOwner(connId);
  if (d) return selection.selectDynamicEntry(d.folderId, d.entryId);
  if (connId.startsWith("dyn:")) return Promise.resolve(false);
  return selection.selectConnection(connId);
}

/** The owner row is the tree's current selection. */
export function ownerSelected(connId: string): boolean {
  const cur = selection.current;
  if (connId.startsWith("dyn:")) return cur.kind === "dynamicEntry" && "dyn:" + cur.entryId === connId;
  return cur.kind === "connection" && cur.id === connId;
}

/** The row by id, read from the store so it works in a window with no tree. */
export async function terminalSessionRow(connId: string, id: string): Promise<TerminalSession | null> {
  const rows = (await api.terminalSessionsList(connId)) ?? [];
  return rows.find((r) => r.id === id) ?? null;
}

/** A second shell like `sess`, for Duplicate and split. A launcher opens
 *  again with its own user, directory and command; a persistent session
 *  gives a plain shell on the host (attaching the same tmux session twice
 *  would take it over), titled with the connection's name. */
export async function reopenLike(sess: { connectionId: string; name: string; terminalSessionId?: string }):
  Promise<{ session_id: string; name: string; terminalSessionId?: string }> {
  const row = sess.terminalSessionId ? await terminalSessionRow(sess.connectionId, sess.terminalSessionId) : null;
  if (row && !row.persistent) {
    const r = await api.sshConnectTerminalSession(row.id);
    return { session_id: r.session_id, name: sess.name, terminalSessionId: row.id };
  }
  const r = await api.sshReopen(sess.connectionId);
  const name = sess.terminalSessionId ? (ownerName(sess.connectionId) || sess.name) : sess.name;
  return { session_id: r.session_id, name };
}

class TreeSessions {
  byConn = $state<Map<string, TerminalSession[]>>(new Map());
  status = $state<Map<string, TerminalSessionsStatus | null>>(new Map());
  /** Row last clicked; drawn as selected while its connection is. */
  selected = $state<{ id: string; connId: string } | null>(null);
  private timers = new Map<string, ReturnType<typeof setTimeout>>();
  // Per connection, the last status request started: an older answer that
  // arrives later must not overwrite a newer one.
  private seq = new Map<string, number>();

  async refresh() {
    let all: TerminalSession[] = [];
    try {
      all = (await api.terminalSessionsList("")) ?? [];
    } catch (e) {
      console.warn("tree sessions load:", e);
      return;
    }
    const m = new Map<string, TerminalSession[]>();
    for (const r of all) m.set(r.connection_id, [...(m.get(r.connection_id) ?? []), r]);
    this.byConn = m;
    await collapsedSessions.load();
    collapsedSessions.prune(new Set(m.keys()));
  }

  of(connId: string): TerminalSession[] {
    return this.byConn.get(connId) ?? [];
  }

  /** Only persistent rows have anything to ask the server about. */
  hasPersistent(connId: string): boolean {
    return this.of(connId).some((r) => r.persistent);
  }

  extraOf(connId: string): string[] {
    return this.status.get(connId)?.extra ?? [];
  }

  stateOf(row: TerminalSession): { state: SessionRowState; activity?: number } {
    return this.status.get(row.connection_id)?.states.find((s) => s.id === row.id) ?? { state: "unknown" };
  }

  /** A session row under connId holds the selection, so the connection row
   *  itself should not look selected and Delete / F2 act on the row. */
  selectedUnder(connId: string): boolean {
    return this.selected?.connId === connId && ownerSelected(connId);
  }

  /** The row Delete / F2 act on: the focused session row; with focus on
   *  another tree row, none (that row's own action applies); otherwise the
   *  clicked one. */
  /** Focus is on a dimmed "on server" row: Delete / F2 do nothing there
   *  (its menu has the actions), and must not fall back to the connection. */
  focusOnExtra(): boolean {
    return !!(document.activeElement as HTMLElement | null)?.closest('[data-kind="session-extra"]');
  }

  targetRow(connId: string): TerminalSession | null {
    const el = (document.activeElement as HTMLElement | null)?.closest<HTMLElement>('[role="treeitem"]');
    if (el) {
      if (el.dataset.kind !== "session") return null;
      return this.of(connId).find((r) => r.id === el.dataset.sessionId) ?? null;
    }
    return this.selectedRow(connId);
  }

  selectedRow(connId: string): TerminalSession | null {
    if (!this.selectedUnder(connId)) return null;
    return this.of(connId).find((r) => r.id === this.selected?.id) ?? null;
  }

  /** Ask the server after a short pause: several changes make one call, and
   *  a session just opened needs a moment to exist. */
  scheduleStatus(connId: string, delayMs = 1200) {
    clearTimeout(this.timers.get(connId));
    this.timers.set(connId, setTimeout(() => void this.refreshStatus(connId), delayMs));
  }

  async refreshStatus(connId: string) {
    const n = (this.seq.get(connId) ?? 0) + 1;
    this.seq.set(connId, n);
    let res: TerminalSessionsStatus | null = null;
    try {
      res = await api.terminalSessionsStatus(connId);
    } catch (e) {
      console.warn("tree sessions status:", e);
    }
    if (this.seq.get(connId) !== n) return;
    this.status = new Map(this.status).set(connId, res);
  }

  /** Open the row. A persistent one goes to its tab when this window
   *  already has it; a launcher opens a new tab every time. */
  async open(row: TerminalSession) {
    // Only a tab on the session the row reaches now (the backend knows
    // each tab's tmux name and user): after the row's tmux box, user or
    // name changed, the row opens as it is now and older tabs keep running
    // as they were. Re-read after the call: a tab may have dropped meanwhile.
    const ids = row.persistent
      ? sessions.tabs.filter((t) => t.terminalSessionId === row.id && t.status === "connected").map((t) => t.sessionId)
      : [];
    const pick = ids.length ? await api.terminalSessionOpenTab(row.id, ids).catch(() => "") : "";
    const tab = pick ? sessions.tabs.find((t) => t.sessionId === pick && t.status === "connected") : undefined;
    if (tab) {
      const holder = paneTabs.findTabForSession(tab.sessionId);
      if (holder) {
        if (holder.hidden) paneTabs.setHidden(holder.tabId, false);
        paneTabs.revealSession(tab.sessionId);
        view.setTab("terminal");
        return;
      }
    }
    if (row.connection_id.startsWith("dyn:")) await this.openDyn(row);
    else await connectionActions.connectOne(row.connection_id, { terminalSessionId: row.id });
    if (row.persistent) this.scheduleStatus(row.connection_id);
  }

  /** A row under an inventory host opens through the dynamic connect path
   *  (the backend routes it), with the same take-over offer as a connect
   *  from the host's own pane. */
  private async openDyn(row: TerminalSession) {
    const host = dynOwner(row.connection_id);
    if (!host) {
      toast.err("The host is no longer in the inventory - refresh the folder.");
      return;
    }
    if (tree.sessionDisabledHint(row.connection_id, host.name)) {
      toast.info(tree.sessionDisabledHint(row.connection_id, host.name)!, 5000);
      return;
    }
    if (!(await askOpen([row.connection_id]))) return;
    connectionActions.clearConnectError(row.connection_id);
    // The host's busy state and stage (its pane's Cancel button), as for a
    // connect to the host itself.
    const untrack = connectionActions.trackConnect(row.connection_id);
    try {
      const res = await withTakeover(() => api.sshConnectTerminalSession(row.id));
      if (!res.ok && res.cancelled) return;
      if (!res.ok) throw res.error;
      const title = `${host.name} - ${row.name}`;
      sessions.add({
        sessionId: res.value.session_id,
        connectionId: row.connection_id,
        name: title,
        hostname: host.hostname,
        terminalSessionId: row.id,
        status: "connected",
      });
      paneTabs.addTab(res.value.session_id, title);
      view.setTab("terminal");
    } catch (e) {
      connectionActions.recordConnectError(row.connection_id, e);
      toast.err(`${host.name} - ${row.name}: ${errMsg(e)}`);
    } finally {
      untrack();
    }
  }

  /** A row whose editor should put the cursor in its name (just added). */
  focusName = $state<string | null>(null);

  /** Before the selected row loses the selection (another row, the
   *  connection, a database row under it): its editor's unsaved edits ask
   *  first. The tree selection does not ask on its own when the connection
   *  stays the same. */
  async release(): Promise<boolean> {
    return this.selected ? confirmLeave() : true;
  }

  /** New session: a row is added (a plain launcher with a free name), the
   *  tree selects it and its editor opens, the name ready to type over. */
  async create(connId: string) {
    if (!(await selectOwner(connId)) || !(await this.release())) return;
    if (!(await view.forceEditorTab(null))) return;
    // Selected only if the user did not move on while it was being added;
    // a failed add leaves the selection as it was.
    const sel = selection.current;
    const before = this.selected;
    const taken = new Set(this.of(connId).map((r) => r.name));
    let name = "session";
    for (let i = 2; taken.has(name); i++) name = `session-${i}`;
    let row: TerminalSession;
    try {
      row = await api.terminalSessionCreateWith(connId, { name, persistent: false, start_dir: "", command: "" });
    } catch (e) {
      toast.err(errMsg(e));
      return;
    }
    collapsedSessions.set(connId, false);
    await this.refresh();
    // Not over edits made in the selected row's editor meanwhile either.
    if (selection.current !== sel || this.selected !== before || (before && hasUnsaved())) return;
    this.focusName = row.id;
    this.selected = { id: row.id, connId };
  }

  /** The row editor's save. Throws, so the editor keeps the input and
   *  shows why. */
  async save(row: TerminalSession, input: TerminalSessionInput) {
    try {
      await api.terminalSessionUpdate(row.id, input);
    } finally {
      // Also after a refusal: an edit whose server rename failed kept its
      // other settings, and the tree must show the row as it is stored.
      await this.refresh();
      // The row may now switch to another user: its old state is not its.
      if (this.hasPersistent(row.connection_id)) this.scheduleStatus(row.connection_id, 0);
    }
  }

  async rename(row: TerminalSession) {
    const name = (await showPrompt(row.persistent ? `Rename session "${row.name}" (also on the server, when it runs there):` : `Rename "${row.name}":`, row.name))?.trim();
    if (!name || name === row.name) return;
    try {
      await api.terminalSessionRename(row.id, name);
    } catch (e) {
      toast.err(errMsg(e));
    }
    await this.refresh();
    this.scheduleStatus(row.connection_id, 0);
  }

  async remove(row: TerminalSession) {
    const running = !["absent", "unknown"].includes(this.stateOf(row).state);
    const ok = await showConfirm({
      title: "Remove from tree",
      message: `Remove "${row.name}" from the tree?` +
        (!row.persistent ? "" : running ? " The session keeps running on the server." : " A session still running on the server is not ended."),
      okLabel: "Remove",
    });
    if (!ok) return;
    try {
      await api.terminalSessionDelete(row.id);
    } catch (e) {
      toast.err(`Remove failed: ${errMsg(e)}`);
    }
    if (this.selected?.id === row.id) this.selected = null;
    await this.refresh();
    this.scheduleStatus(row.connection_id, 0);
  }

  async end(connId: string, name: string, rowId?: string) {
    const host = ownerName(connId) || "the host";
    const ok = await showConfirm({
      title: "End session",
      message: `End "${name}" on ${host}? Everything running in it stops.`,
      okLabel: "End session",
      danger: true,
    });
    if (!ok) return;
    try {
      if (rowId) await api.terminalSessionEnd(rowId);
      else await api.terminalSessionEndByName(connId, name);
      toast.info(`Session "${name}" ended`);
    } catch (e) {
      toast.err(`End session failed: ${errMsg(e)}`);
    }
    this.scheduleStatus(connId, 300);
  }

  /** A session found on the server gets a row. */
  async adopt(connId: string, name: string) {
    try {
      await api.terminalSessionCreate(connId, name);
    } catch (e) {
      toast.err(errMsg(e));
    }
    await this.refresh();
    this.scheduleStatus(connId, 0);
  }
}

export const treeSessions = new TreeSessions();
