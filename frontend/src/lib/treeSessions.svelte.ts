// The session rows listed under their connection in the tree: persistent
// (tmux) ones and plain launchers. Rows come from one IPC; the state of the
// persistent ones on the server is asked only when
// something here changed (a session of that connection came or went, or the
// user acted on a row) - never polled.

import { api, type TerminalSession, type TerminalSessionInput, type TerminalSessionsStatus, type TerminalSessionStateName } from "./api";
import { selection, sessions, paneTabs, tree, view } from "./stores.svelte";
import { collapsedSessions } from "./treeState.svelte";
import { toast } from "./toast.svelte.ts";
import { showPrompt } from "./promptModal.svelte.ts";
import { showConfirm } from "./confirmModal.svelte.ts";
import { errMsg } from "./connectErrors";
import { launcherModal } from "./launcherModal.svelte.ts";
import { connectionActions } from "./connectionActions.svelte";

export type SessionRowState = TerminalSessionStateName | "unknown";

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
  Promise<{ session_id: string; name: string; terminalSessionId?: string; terminalSessionKey?: string }> {
  const row = sess.terminalSessionId ? await terminalSessionRow(sess.connectionId, sess.terminalSessionId) : null;
  if (row && !row.persistent) {
    const r = await api.sshConnectTerminalSession(row.id);
    return { session_id: r.session_id, name: sess.name, terminalSessionId: row.id, terminalSessionKey: r.launch_key || undefined };
  }
  const r = await api.sshReopen(sess.connectionId);
  const name = sess.terminalSessionId ? (tree.connectionById(sess.connectionId)?.name ?? sess.name) : sess.name;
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
    return this.selected?.connId === connId
      && selection.current.kind === "connection" && selection.current.id === connId;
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
    // Not a tab that reached another session than the row would now (tmux
    // turned on, another user, also one inherited from the connection): it
    // keeps running as it was, and this opens the row as it is now. The
    // backend names both (launch_key), so they compare like for like.
    // A tab without a key (restored by an older build, a redocked one) is
    // taken by id; a keyed one only after the key was read and matches.
    const mine = row.persistent
      ? sessions.tabs.filter((t) => t.terminalSessionId === row.id && t.status === "connected")
      : [];
    let tab = mine.find((t) => !t.terminalSessionKey);
    if (!tab && mine.length > 0) {
      const key = await api.terminalSessionLaunchKey(row.id).catch(() => "");
      tab = key ? mine.find((t) => t.terminalSessionKey === key) : undefined;
    }
    if (tab) {
      const holder = paneTabs.findTabForSession(tab.sessionId);
      if (holder) {
        if (holder.hidden) paneTabs.setHidden(holder.tabId, false);
        paneTabs.revealSession(tab.sessionId);
        view.setTab("terminal");
        return;
      }
    }
    await connectionActions.connectOne(row.connection_id, { terminalSessionId: row.id });
    if (row.persistent) this.scheduleStatus(row.connection_id);
  }

  create(connId: string) {
    launcherModal.create(connId);
  }

  edit(row: TerminalSession) {
    launcherModal.edit(row);
  }

  /** The dialog's save. A new row is opened right away. Throws, so the
   *  dialog can keep the input and show why. */
  async save(connId: string, row: TerminalSession | null, input: TerminalSessionInput) {
    let saved: TerminalSession;
    try {
      saved = row
        ? await api.terminalSessionUpdate(row.id, input)
        : await api.terminalSessionCreateWith(connId, input);
    } finally {
      // Also after a refusal: an edit whose server rename failed kept its
      // other settings, and the tree must show the row as it is stored.
      if (row) {
        await this.refresh();
        // The row may now switch to another user: its old state is not its.
        if (this.hasPersistent(connId)) this.scheduleStatus(connId, 0);
      }
    }
    if (!row) {
      collapsedSessions.set(connId, false);
      await this.refresh();
      if (this.hasPersistent(connId)) this.scheduleStatus(connId, 0);
    }
    if (!row) void this.open(saved);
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
    const host = tree.connectionById(connId)?.name ?? "the host";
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
