// Singleton handlers for "operate on these connections / folders"
// actions triggered from any tree location (context menu, batch panel,
// keyboard shortcut later). Each `open*` function tells App.svelte which
// modal to render; the modals close themselves through these same flags.

import { openTogether } from "./openTogether";
import { askOpen } from "./askOpen";
import { api, type Connection, type InheritableSettings } from "./api";
import { treeSessions, terminalSessionRow } from "./treeSessions.svelte";
import { splitHostInput, hostOverrides } from "./hostInput";
import { tree, sessions, paneTabs, view, selection, credentials, type PaneNode } from "./stores.svelte";
import { catalogBindGate } from "./catalogBindGate.svelte";
import { vncSessions } from "./vncState.svelte.ts";
import { kafkaTabs, kafkaEnabledFor } from "./kafkaState.svelte";
import { connectionCheck } from "./connectionCheck.svelte";
import { afterMove, beforeMove, readHosts } from "./folderSettings";
import { serviceCards, toggleCard } from "./serviceCards.svelte.ts";
import { dbTabs, dbEnabledFor, dbTabTitle, dbTargetsFor, dbTreeRows } from "./dbState.svelte";
import { askLogin } from "./loginModal.svelte.ts";
import { showPrompt } from "./promptModal.svelte.ts";
import { showConfirm } from "./confirmModal.svelte.ts";
import { toast } from "./toast.svelte.ts";
import { isMobile } from "./platform";
import { unwrapRaw, errMsg } from "./connectErrors";
import { presenceTakeover, isBusyElsewhere } from "./presenceTakeover.svelte.ts";
import { EventsOn } from "./wailsRuntime";
import { connectPrefs, BULK_CONCURRENT, BULK_STAGGER_MS, BULK_CONFIRM_ABOVE } from "./connectPrefs.svelte";
import { tunnels } from "./tunnels.svelte.ts";
import type { MenuItem } from "./contextMenu.svelte.ts";
import { IconPlay, IconStop, IconTunnel, IconTerminal, IconX, IconMonitor, IconDb, IconKafka, IconActivity } from "./iconMap";

// Bulk connect limits come from Settings -> Connection (connectPrefs):
// confirm above N hosts, at most N handshakes at once, a stagger between
// starts. See connectPrefs.svelte.ts for why the parallelism is capped -
// a bastion's MaxStartups drops handshakes past ~10 in flight.

const sleep = (ms: number) => new Promise<void>((r) => setTimeout(r, ms));

// runPooled runs task(item, index) over items with at most `limit`
// in flight at once, staggering each start by staggerMs. Never rejects
// (like Promise.allSettled) - returns the settled results in input order
// so callers can count successes.
async function runPooled<T>(
  items: T[],
  limit: number,
  staggerMs: number,
  task: (item: T, index: number) => Promise<void>,
): Promise<PromiseSettledResult<void>[]> {
  const results: PromiseSettledResult<void>[] = new Array(items.length);
  let next = 0;
  const worker = async () => {
    for (;;) {
      const i = next++;
      if (i >= items.length) return;
      if (staggerMs > 0) await sleep(staggerMs);
      try {
        await task(items[i], i);
        results[i] = { status: "fulfilled", value: undefined };
      } catch (e) {
        results[i] = { status: "rejected", reason: e };
      }
    }
  };
  const workers = Array.from({ length: Math.min(limit, items.length) }, () => worker());
  await Promise.all(workers);
  return results;
}

// isTransientConnectError flags failures worth a single auto-retry.
// Excludes anything credential / cryptographic so a wrong password
// doesn't burn the saved value twice or spam the audit log. Matches
// the same lower-cased substring style as connectErrors.ts.
export function isTransientConnectError(e: unknown): boolean {
  const raw =
    typeof e === "object" && e && "message" in (e as any)
      ? String((e as any).message)
      : String(e);
  const lower = unwrapRaw(raw).toLowerCase();
  return (
    lower.includes("no such host") ||
    lower.includes("connection refused") ||
    lower.includes("i/o timeout") ||
    lower.includes("connection reset by peer") ||
    lower.includes("network is unreachable") ||
    lower.includes("temporary failure in name resolution") ||
    lower.includes("context deadline exceeded")
  );
}

// withTakeover wraps any connect/refresh attempt so a "profile is live
// on another machine" failure surfaces the take-over dialog instead of
// a raw error. On the user taking over (or connecting anyway) the
// attempt is retried once; on cancel the caller sees `cancelled` and
// should treat it as a quiet no-op (no error toast). Shared by every
// connect path (saved connections, bulk, dynamic entries, dynamic
// double-click) and the manual dynamic-folder refresh so they all offer
// the same hand-over instead of only connectOne.
type TakeoverOutcome<T> =
  | { ok: true; value: T }
  | { ok: false; cancelled: true }
  | { ok: false; cancelled: false; error: unknown };

// One bulk connect's hosts still waiting for a pool slot, and the ones the
// user cancelled while they waited (see cancelQueued).
interface QueuedBatch {
  queued: Set<string>;
  cancelled: Set<string>;
}

export async function withTakeover<T>(attempt: () => Promise<T>): Promise<TakeoverOutcome<T>> {
  try {
    return { ok: true, value: await attempt() };
  } catch (firstErr) {
    const busy = isBusyElsewhere(firstErr);
    if (!busy) return { ok: false, cancelled: false, error: firstErr };
    const decision = await presenceTakeover.ask(busy.profileId, busy.owner);
    if (decision !== "retry") return { ok: false, cancelled: true };
    try {
      return { ok: true, value: await attempt() };
    } catch (retryErr) {
      return { ok: false, cancelled: false, error: retryErr };
    }
  }
}

// syncCatalogWithTakeover: Sync now on a catalog whose VPN profile is up
// on another machine offers the take-over (background passes never ask).
// A declined take-over resolves quietly.
export async function syncCatalogWithTakeover(id: string): Promise<void> {
  const res = await withTakeover(() => api.catalogSyncNow(id));
  if (!res.ok && !res.cancelled) throw res.error;
}

// FolderPicker modal state
interface MoveTarget {
  connIds: string[];
  folderIds: string[];
  excludeIds: Set<string>;
  title: string;
}

// The ids without any of their ancestors among them.
function topLevelOnly(ids: string[], parentOf: (id: string) => string | null): string[] {
  const chosen = new Set(ids);
  return ids.filter((id) => {
    for (let p = parentOf(id), n = 0; p && n < 10000; p = parentOf(p), n++) if (chosen.has(p)) return false;
    return true;
  });
}

// Deletes one by one and carries on past a failure; one toast sums up the
// failures (not one per item). Returns the ids that went. The caller
// reloads and then drops what is gone from the selection
// (selection.dropMissing), cascades included. Shared by every delete flow.
export async function deleteEach(ids: string[], del: (id: string) => Promise<unknown>): Promise<string[]> {
  const gone: string[] = [];
  let first = "";
  for (const id of ids) {
    try { await del(id); gone.push(id); } catch (e) { first ||= unwrapRaw(String((e as any)?.message ?? e)); }
  }
  const failed = ids.length - gone.length;
  if (failed) toast.err(failed === ids.length ? `Delete failed: ${first}` : `${failed} of ${ids.length} not deleted: ${first}`);
  return gone;
}

class ConnectionActionsStore {
  // Reconnects in flight by session id (not reactive): a second click or a
  // batch reconnect of the same tab waits for that attempt and gets its
  // result instead of starting another one.
  private reconnecting = new Map<string, Promise<void>>();

  // Reconnect an open SSH session in place: tear it down, open a new one
  // for the same connection and swap it into the panes that showed the
  // old one. Throws on failure (the caller reports). Name/hostname come
  // off the tab, not tree.connectionById: a dynamic-inventory session's
  // connectionId is "dyn:<entryId>", which sshReopen resolves backend-side.
  reconnectSession(oldId: string): Promise<void> {
    const running = this.reconnecting.get(oldId);
    if (running) return running;
    const p = this.reconnectOnce(oldId).finally(() => this.reconnecting.delete(oldId));
    this.reconnecting.set(oldId, p);
    return p;
  }

  private async reconnectOnce(oldId: string): Promise<void> {
    const sess = sessions.tabs.find((s) => s.sessionId === oldId);
    if (!sess) return;
    // A connection disabled while its session was open keeps that session
    // (disabling leaves open sessions alone), so refuse before the
    // teardown: the backend would refuse the reopen only after it.
    const off = tree.sessionDisabledHint(sess.connectionId, sess.name);
    if (off) throw new Error(off);
    // The tree may not know (an inventory session restored before its
    // folder was loaded): the backend resolves it the way sshReopen will.
    await api.connectionCheckEnabled(sess.connectionId);
    // A session whose row was removed meanwhile: check before the
    // teardown, and go on as a plain shell rather than failing every time.
    let tsId = sess.terminalSessionId;
    if (tsId && !(await terminalSessionRow(sess.connectionId, tsId))) {
      toast.info(`${sess.name}: the session was removed from the tree, reconnecting as a plain shell`);
      tsId = undefined;
    }
    // Tear down first so the new session doesn't share quirks with the
    // dying one (forwards / SFTP cache live on Session). The tab itself
    // stays until the new session is up: when the host is still down the
    // pane keeps its Reconnect button and shows why the attempt failed,
    // instead of losing the session it was bound to. Its events are
    // detached first, so the teardown's own "disconnected" cannot
    // overwrite that or auto-close the tab.
    sessions.detachEvents(oldId);
    try { await api.sshDisconnect(oldId); } catch { /* already gone */ }
    sessions.setStatus(oldId, "connecting", "reconnecting");
    let r: Awaited<ReturnType<typeof api.sshReopen>>;
    try {
      r = tsId
        ? await api.sshConnectTerminalSession(tsId)
        : await api.sshReopen(sess.connectionId);
    } catch (e) {
      sessions.setStatus(oldId, "disconnected", `reconnect failed: ${unwrapRaw(String((e as any)?.message ?? e))}`);
      throw e;
    }
    sessions.remove(oldId);
    sessions.add({
      sessionId: r.session_id,
      connectionId: sess.connectionId,
      name: tsId || !sess.terminalSessionId ? sess.name : (tree.connectionById(sess.connectionId)?.name ?? sess.name),
      hostname: sess.hostname,
      terminalSessionId: tsId,
      status: "connected",
    });
    paneTabs.swapSessionId(oldId, r.session_id);
  }

  // Reconnect several (selected tabs) under the bulk-connect limits, one
  // summary toast at the end. Local shells and VNC are left out.
  async reconnectSessions(ids: string[]): Promise<void> {
    const ssh = ids.filter((id) => {
      const s = sessions.tabs.find((x) => x.sessionId === id);
      return s && (s.kind ?? "ssh") === "ssh";
    });
    if (ssh.length === 0) {
      toast.info("No SSH session among the selected tabs");
      return;
    }
    await connectPrefs.load();
    toast.info(`Reconnecting ${ssh.length} session${ssh.length === 1 ? "" : "s"}...`);
    const failed: string[] = [];
    await runPooled(ssh, connectPrefs.get(BULK_CONCURRENT), connectPrefs.get(BULK_STAGGER_MS), async (id) => {
      const name = sessions.tabs.find((x) => x.sessionId === id)?.name ?? id;
      try {
        await this.reconnectSession(id);
      } catch (e) {
        failed.push(`${name}: ${unwrapRaw(String((e as any)?.message ?? e))}`);
        throw e;
      }
    });
    if (failed.length === 0) toast.ok(`Reconnected ${ssh.length} session${ssh.length === 1 ? "" : "s"}`);
    else toast.err(`${failed.length} of ${ssh.length} failed to reconnect:\n${failed.join("\n")}`);
  }

  // Move-to-folder modal
  movePending = $state<MoveTarget | null>(null);

  // Delete modal: items + a pending op fired on confirm. Shared by
  // the connections tree AND the credentials tree - DeleteConfirm
  // renders all four kinds.
  deleteItems = $state<Array<{ kind: "folder" | "connection" | "credentialFolder" | "credential"; name: string; detail?: string; warn?: string }>>([]);
  deletePending: (() => Promise<void>) | null = null;

  openMoveTo(connIds: string[], folderIds: string[]) {
    // Exclude every folder being moved and all its descendants.
    const exclude = new Set<string>(folderIds);
    // A catalog's root goes only to the top or into a local folder.
    if (folderIds.some((id) => tree.folderById(id)?.catalog_id)) {
      for (const f of tree.folders) {
        if (f.catalog_id || tree.isDynamic(f.id)) exclude.add(f.id);
      }
    }
    for (const fid of folderIds) {
      collectDescendantFolderIds(fid, exclude);
    }
    this.movePending = {
      connIds,
      folderIds,
      excludeIds: exclude,
      title:
        `Move ${connIds.length + folderIds.length} item${
          connIds.length + folderIds.length === 1 ? "" : "s"
        } to…`,
    };
  }

  async commitMove(targetFolderId: string | null) {
    const m = this.movePending;
    this.movePending = null;
    if (!m) return;
    await readHosts(m.folderIds);
    const was = beforeMove(m.connIds, m.folderIds);
    // Run sequentially: parallel updates against the same SQLite file
    // produce "database is locked" failures which the IPC layer swallows
    // - we'd then see ~50% of the rows actually move and no error.
    for (const id of m.connIds) {
      try {
        await api.connectionsUpdate({
          id,
          folderId: targetFolderId ?? undefined,
          clearFolder: targetFolderId === null,
        });
      } catch (e) { console.error("move conn failed", id, e); }
    }
    for (const id of m.folderIds) {
      try {
        await api.foldersUpdate({
          id,
          parentId: targetFolderId ?? undefined,
          clearParent: targetFolderId === null,
        });
      } catch (e) { console.error("move folder failed", id, e); }
    }
    if (await tree.load()) afterMove(was);
  }

  cancelMove() { this.movePending = null; }

  // Flip favorite on every passed connection. Used by the right-click
  // menu so the user can star without opening the editor.
  async toggleFavorites(ids: string[]) {
    const conns = ids
      .map((id) => tree.connectionById(id))
      .filter((c): c is Connection => !!c);
    if (conns.length === 0) return;
    // If any in the set isn't a favourite, the gesture promotes the
    // whole set. Otherwise, demote.
    const target = !conns.every((c) => c.favorite);
    for (const c of conns) {
      try { await api.connectionsUpdate({ id: c.id, favorite: target }); }
      catch (e) { console.error("toggle favorite failed", c.id, e); }
    }
    await tree.load();
  }

  // Disable / enable connections from the tree. Disabling sets the flag on
  // each connection; enabling clears it, or sets it to false when a
  // disabled folder above would still cover the connection (an opt-out).
  async setDisabled(ids: string[], disabled: boolean) {
    for (const id of ids) {
      const c = tree.connectionById(id);
      if (!c) continue;
      const overrides: InheritableSettings = { ...(c.overrides ?? {}) };
      if (disabled) overrides.disabled = true;
      else if (tree.isFolderDisabled(c.folder_id ?? null)) overrides.disabled = false;
      else delete overrides.disabled;
      try { await api.connectionsUpdate({ id: c.id, overrides }); }
      catch (e) { toast.err(`${c.name}: ${errMsg(e)}`, 8000); }
    }
    await tree.load();
  }

  // The same for folders: the flag covers everything under the folder.
  // Enabling goes parents first and works out each folder's flag from the
  // updates that have landed, so a folder enabled together with its parent
  // drops its own flag instead of keeping an opt-out it no longer needs,
  // and keeps false when that parent's update failed and it stays disabled.
  async setFoldersDisabled(ids: string[], disabled: boolean) {
    const picked = new Set(ids);
    // Picked folders whose update failed: they keep the flag they had.
    const failed = new Set<string>();
    // Whether a folder resolves disabled after the updates so far, worked
    // out once per folder: a picked folder that was updated keeps false
    // only under a folder still disabled, any other keeps its own flag,
    // and a folder without one takes its parent's state. A folder is
    // asked about only once its own update is done, since only folders
    // below it ask and those come later in the parents-first order.
    const after = new Map<string, boolean>();
    const offAfter = (id: string | null): boolean => {
      const f = tree.folderById(id);
      if (!f) return false;
      const known = after.get(f.id);
      if (known != null) return known;
      after.set(f.id, false); // a parent cycle in bad data ends here
      const parentOff = offAfter(f.parent_id ?? null);
      const updated = picked.has(f.id) && !failed.has(f.id);
      const own = updated ? (parentOff ? false : undefined) : f.settings?.disabled;
      const v = own ?? parentOff;
      after.set(f.id, v);
      return v;
    };
    const depth = (id: string): number => {
      let d = 0;
      let cur = tree.folderById(tree.folderById(id)?.parent_id ?? null);
      while (cur && d < 10000) {
        d++;
        cur = tree.folderById(cur.parent_id ?? null);
      }
      return d;
    };
    const order = [...ids].sort((x, y) => depth(x) - depth(y));
    for (const id of order) {
      const f = tree.folderById(id);
      if (!f) continue;
      const settings: InheritableSettings = { ...(f.settings ?? {}) };
      if (disabled) settings.disabled = true;
      else if (offAfter(f.parent_id ?? null)) settings.disabled = false;
      else delete settings.disabled;
      try { await api.foldersUpdate({ id: f.id, settings }); }
      catch (e) {
        failed.add(f.id);
        toast.err(`${f.name}: ${errMsg(e)}`, 8000);
      }
    }
    await tree.load();
  }

  // And for inventory hosts, kept by the provider's id across refreshes.
  async setDynamicDisabled(targets: Array<{ folderId: string; entryId: string }>, disabled: boolean) {
    const folders = new Set<string>();
    for (const t of targets) {
      try { await api.dynamicEntrySetDisabled(t.entryId, disabled); }
      catch (e) { toast.err(errMsg(e), 8000); }
      folders.add(t.folderId);
    }
    for (const f of folders) await tree.loadDynamicEntries(f);
  }

  // A disabled connection is not opened from any gesture. The backend
  // refuses too; this says why without a failed attempt in the editor.
  private refuseDisabled(id: string): boolean {
    if (!tree.isConnectionDisabled(id)) return false;
    const c = tree.connectionById(id);
    toast.info(tree.disabledHint(c?.name ?? "This connection", c?.overrides?.disabled === true, c?.folder_id ?? null), 5000);
    return true;
  }

  // Last failed connect attempt: connectionID -> {message, debug lines}.
  // DetailPane reads this to render the same error + diagnostics it
  // would have shown if its own Connect button had been pressed. Any
  // path that calls api.sshConnect (TreeNode double-click, Enter,
  // BatchPanel Connect-all, etc.) should funnel through connectOne /
  // connectMany so the user sees the failure in the editor pane.
  lastConnectError = $state<Record<string, { message: string; debug: string[] }>>({});

  // Public alias - TreeNode's dynamic double-click path calls this
  // directly because it doesn't go through connectOne/connectMany.
  recordConnectError(connectionID: string, e: unknown) {
    this.recordFailure(connectionID, e);
  }

  // Bumped by every clear: a failure still fetching its diagnostics from
  // before it is not written after it.
  private errorGen = 0;

  private recordFailure(connectionID: string, e: unknown) {
    const gen = this.errorGen;
    const message =
      typeof e === "object" && e && "message" in (e as any)
        ? String((e as any).message)
        : String(e);
    // Pull buffered debug; ignore fetch failures so we still surface
    // the original error.
    api.sshGetConnectDebug(connectionID).then(
      (lines) => {
        if (gen !== this.errorGen) return;
        this.lastConnectError = {
          ...this.lastConnectError,
          [connectionID]: { message, debug: lines ?? [] },
        };
      },
      () => {
        if (gen !== this.errorGen) return;
        this.lastConnectError = {
          ...this.lastConnectError,
          [connectionID]: { message, debug: [] },
        };
      },
    );
  }

  // In-flight connects, keyed by connectionID, with the latest progress
  // stage the backend reported ("TCP dial ...", "Waiting for browser
  // sign-in", ...). Empty string = in flight but no stage yet.
  //
  // This lives in the store rather than in a component because connects are
  // started from several places (tree double-click, multi-select connect,
  // the detail pane) while at most ONE detail pane is mounted. A component-
  // local flag can only describe the host that pane happens to be showing,
  // so connecting a folder of hosts from the tree left every other host with
  // no visible state at all - the case that made a queued opkssh sign-in
  // look like nothing was happening.
  connectStage = $state<Record<string, string>>({});
  // Attempts in flight per id: two can overlap (the detail pane's
  // override connect and a terminal from the tunnels panel), and the entry
  // stays until the last of them settles.
  private connectRefs = new Map<string, number>();

  // Mark a connect as in flight and subscribe to its progress events. The
  // returned function must be called when the attempt settles; it
  // unsubscribes and clears the entry once no other attempt for the same
  // id is still running.
  trackConnect(connectionID: string, initialStage = ""): () => void {
    const refs = this.connectRefs.get(connectionID) ?? 0;
    this.connectRefs.set(connectionID, refs + 1);
    if (refs === 0 || !(connectionID in this.connectStage)) {
      this.connectStage = { ...this.connectStage, [connectionID]: initialStage };
    }
    const un = EventsOn(`connect_progress:${connectionID}`, (stage: string) => {
      // Ignore a late event that arrives after the attempt settled, which
      // would otherwise resurrect a finished connect as in-flight.
      if (!(connectionID in this.connectStage)) return;
      this.connectStage = { ...this.connectStage, [connectionID]: stage };
    });
    let done = false;
    return () => {
      if (done) return;
      done = true;
      un();
      const left = (this.connectRefs.get(connectionID) ?? 1) - 1;
      if (left > 0) {
        this.connectRefs.set(connectionID, left);
        return;
      }
      this.connectRefs.delete(connectionID);
      const next = { ...this.connectStage };
      delete next[connectionID];
      this.connectStage = next;
    };
  }

  // Update the stage of an attempt already being tracked. Used when a queued
  // connect leaves the pool's waiting room and actually starts.
  setConnectStage(connectionID: string, stage: string) {
    if (!(connectionID in this.connectStage)) return;
    this.connectStage = { ...this.connectStage, [connectionID]: stage };
  }

  // Bulk connects with hosts still queued behind the throttle. Those have
  // not called the backend yet, so SshCancelConnect has nothing to abort -
  // there is no in-flight attempt; each batch checks its own cancelled set
  // before starting a host instead. Per batch, not one shared set by id:
  // a new batch for the same host must neither clear an earlier batch's
  // cancel nor be cancelled by it.
  private queuedBatches = new Set<QueuedBatch>();

  private openBatch(ids: string[]): QueuedBatch {
    const b: QueuedBatch = { queued: new Set(ids), cancelled: new Set() };
    this.queuedBatches.add(b);
    return b;
  }

  // Called when a batch's worker picks a host up: true if the user
  // cancelled it while it waited, and it must not reach the backend.
  private leaveQueue(b: QueuedBatch, id: string): boolean {
    b.queued.delete(id);
    return b.cancelled.has(id);
  }

  // Cancel a connect that is still queued, and with it every other host
  // still waiting in the same batch. Returns true when that was all there
  // was to cancel (handled frontend-side, no backend call); false when the
  // id was not queued, or also has an attempt in flight that the caller
  // still has to cancel on the backend.
  //
  // Cancelling the whole batch rather than one host: a bulk connect is one
  // action, so cancelling it should be one action too - 16 clicks to undo
  // one click is not a cancel. Hosts already in flight keep going; they have
  // reached the backend and have their own Cancel. Other batches are left
  // alone.
  cancelQueued(connectionID: string): boolean {
    const hit = [...this.queuedBatches].filter((b) => b.queued.has(connectionID));
    if (hit.length === 0) return false;
    const next = { ...this.connectStage };
    for (const b of hit) {
      for (const id of b.queued) {
        b.cancelled.add(id);
        if (!this.hasActiveAttempt(id)) delete next[id];
      }
    }
    this.connectStage = next;
    return !this.hasActiveAttempt(connectionID);
  }

  // True when id has an attempt in flight besides the ones still waiting
  // in a batch queue (each queued one holds a tracking reference too).
  private hasActiveAttempt(id: string): boolean {
    let waiting = 0;
    for (const b of this.queuedBatches) if (b.queued.has(id)) waiting++;
    return (this.connectRefs.get(id) ?? 0) > waiting;
  }


  // A login or setting was saved: errors from before it say nothing about
  // the next connect (a bastion's fix clears the hosts behind it too).
  clearConnectErrors() {
    this.errorGen++;
    if (Object.keys(this.lastConnectError).length > 0) this.lastConnectError = {};
  }

  clearConnectError(connectionID: string) {
    if (!(connectionID in this.lastConnectError)) return;
    const next = { ...this.lastConnectError };
    delete next[connectionID];
    this.lastConnectError = next;
  }

  // Connect to a single connection. Adds the session + tab on success,
  // records the failure (message + buffered debug) on error so the
  // editor pane can show it.
  // The DEFAULT connect action for a double-click / Enter on a
  // connection. Normally SSH, but a connection with "VNC as default"
  // set (vnc_default + vnc_enabled resolved true) opens the VNC console
  // instead - for a host reached only over VNC (a Windows box, a
  // KVM-over-IP console). The explicit Connect button and batch connects
  // still go through connectOne (SSH); this only governs the default
  // gesture. Falls back to SSH if resolving fails.
  // A tunnel-only connection starts its tunnel in the tunnel manager (no
  // tab); "Open terminal" in the right-click menu is the way to a shell.
  // asked: the caller has had the "ask before opening" answer for it.
  async connectDefault(id: string, asked = false): Promise<boolean> {
    const c = tree.connectionById(id);
    if (!c) return false;
    if (tree.isConnectionDisabled(id)) {
      // A Database or Kafka default still brings its open tab forward, as
      // the direct open does: openDb / openKafka look for the tab first and
      // refuse only a new session. Any other default is refused here. The
      // order of the checks below is the one the enabled path takes.
      if (c.protocol !== "local" && c.protocol !== "web") {
        try {
          const r = await api.connectionsResolve(id);
          if (!r?.tunnel_only && !(r?.vnc_enabled && r?.vnc_default)) {
            if (r?.kafka_enabled && r?.kafka_default) return this.openKafka(id, asked);
            if (r?.db_enabled && r?.db_default) return this.openDb(id, r.db_default_target ?? "", asked);
          }
        } catch {
          // resolve failed - refused below
        }
      }
      this.refuseDisabled(id);
      return false;
    }
    if (c.protocol === "local") return (asked || (await askOpen([id]))) && this.connectLocal(c);
    if (c.protocol === "web") return this.openWeb(c.id, asked);
    // Unbound catalog slots are asked for here, on the click.
    if (!(await catalogBindGate([id]))) { this.clearConnectError(id); return false; }
    try {
      const r = await api.connectionsResolve(id);
      if (r?.tunnel_only) {
        return this.startTunnelDefault(c, asked);
      }
      if (r?.vnc_enabled && r?.vnc_default) {
        return this.openVncConnection(id, asked);
      }
      if (r?.kafka_enabled && r?.kafka_default) {
        return this.openKafka(id, asked);
      }
      if (r?.db_enabled && r?.db_default) {
        // The default database: the connection's own unless one of the
        // listed ones is marked default.
        return this.openDb(id, r.db_default_target ?? "", asked);
      }
    } catch {
      // resolve failed - fall through to a normal SSH connect
    }
    return this.connectOne(id, { asked });
  }

  // Connections flagged "open in the background" get their tab hidden as soon
  // as it exists: the session is live and keeps running, it just stays out of
  // the tab bar. Applied here rather than inside addTab so an explicitly
  // opened tab (duplicate, split, restore) is never hidden by surprise.
  private applyOpenHidden(c: { open_hidden?: boolean }, sessionId: string) {
    if (!c.open_hidden) return;
    const holds = (n: PaneNode): boolean =>
      n.kind === "pane" ? n.sessionId === sessionId : holds(n.a) || holds(n.b);
    const tab = paneTabs.tabs.find((t) => holds(t.root));
    if (tab) paneTabs.setHidden(tab.tabId, true);
  }

  // terminalSessionId opens a named persistent session of the connection:
  // same flow, its own tab title.
  async connectOne(id: string, opts?: { overrideCredentialId?: string; terminalSessionId?: string; asked?: boolean }): Promise<boolean> {
    const c = tree.connectionById(id);
    if (!c) return false;
    if (this.refuseDisabled(id)) return false;
    // Local-shell connection: spawn a local PTY running its initial
    // command (telnet / serial / "claude" / a REPL). No SSH dial, no
    // credential override, no WG take-over - none of that applies.
    if (c.protocol === "web") return this.openWeb(c.id, opts?.asked);
    if (!opts?.asked && !(await askOpen([id]))) { this.clearConnectError(id); return false; }
    if (c.protocol === "local") return this.connectLocal(c);
    if (!(await catalogBindGate([id]))) { this.clearConnectError(id); return false; }
    const override = opts?.overrideCredentialId ?? "";
    // In the store, so the detail pane's Connect button and the tree row
    // show the attempt and its stage whichever gesture started it.
    const untrack = this.trackConnect(c.id);
    try {
      // Inside the try: a failed lookup is a connect failure like any other.
      const row = opts?.terminalSessionId ? await terminalSessionRow(c.id, opts.terminalSessionId) : null;
      if (opts?.terminalSessionId && !row) {
        toast.err("That session no longer exists.");
        return false;
      }
      const attempt = async () => row
        ? api.sshConnectTerminalSession(row.id)
        : override
          ? api.sshConnectWithOverride(c.id, override)
          : api.sshConnect(c.id);
      const title = row ? `${c.name} - ${row.name}` : c.name;
      // A synced WG profile up on another machine offers a take-over
      // (withTakeover); a transient failure gets one silent retry.
      const res = await withTakeover(attempt);
      if (!res.ok && res.cancelled) return false; // user declined - quiet
      let r;
      if (res.ok) {
        r = res.value;
      } else if (isTransientConnectError(res.error)) {
        // Single auto-retry on transient classes - DNS hiccup, the
        // host wasn't up yet, brief network blip. Auth / handshake /
        // host-key failures are never retried (same outcome twice
        // burns the user's saved password + spams the audit log).
        await new Promise((resolve) => setTimeout(resolve, 800));
        r = await attempt();
      } else {
        throw res.error;
      }
      sessions.add({
        sessionId: r.session_id,
        connectionId: c.id,
        name: title,
        hostname: c.hostname,
        terminalSessionId: row?.id,
        status: "connected",
      });
      paneTabs.addTab(r.session_id, title);
      // A session the user asked for by name is shown, whatever the
      // connection's own "open hidden" says.
      if (!row) this.applyOpenHidden(c, r.session_id);
      if (row || !c.open_hidden) view.setTab("terminal");
      this.clearConnectError(c.id);
      return true;
    } catch (e) {
      this.recordFailure(c.id, e);
      return false;
    } finally {
      untrack();
    }
  }

  // connectSessionOnly dials a saved connection and registers the session,
  // but opens NO tab. Restoring a split tab needs one session per pane and a
  // single tab built from the tree afterwards (see paneSpec.ts); connectOne
  // would give it one tab per pane instead.
  //
  // open_hidden is deliberately not applied: the pane layout being restored is
  // the explicit instruction about where this session goes, and it outranks
  // the connection's default placement.
  async connectSessionOnly(id: string, terminalSessionId?: string): Promise<string | null> {
    const c = tree.connectionById(id);
    if (!c) return null;
    if (this.refuseDisabled(id)) return null;
    try {
      if (c.protocol === "local") {
        const r = await api.localConnect(c.id);
        sessions.add({
          sessionId: r.session_id,
          connectionId: c.id,
          name: c.name,
          hostname: r.display || r.kind,
          status: "connected",
          kind: "local",
        });
        this.clearConnectError(c.id);
        return r.session_id;
      }
      const row = terminalSessionId ? await terminalSessionRow(c.id, terminalSessionId) : null;
      if (terminalSessionId && !row) {
        toast.info(`${c.name}: the saved session no longer exists, opened a plain shell`);
      }
      // Same take-over offer and single transient retry as connectOne.
      const attempt = () => (row ? api.sshConnectTerminalSession(row.id) : api.sshConnect(c.id));
      const res = await withTakeover(attempt);
      if (!res.ok && res.cancelled) return null;
      let r;
      if (res.ok) {
        r = res.value;
      } else if (isTransientConnectError(res.error)) {
        await new Promise((resolve) => setTimeout(resolve, 800));
        r = await attempt();
      } else {
        throw res.error;
      }
      sessions.add({
        sessionId: r.session_id,
        connectionId: c.id,
        name: row ? `${c.name} - ${row.name}` : c.name,
        hostname: c.hostname,
        terminalSessionId: row?.id,
        status: "connected",
      });
      this.clearConnectError(c.id);
      return r.session_id;
    } catch (e) {
      this.recordFailure(c.id, e);
      return null;
    }
  }

  // connectLocal opens a saved local-shell connection. The session is
  // tagged kind:"local" so the pane correctly disables SFTP / VNC /
  // reconnect (they don't apply to a local PTY).
  async connectLocal(c: Connection): Promise<boolean> {
    try {
      const r = await api.localConnect(c.id);
      sessions.add({
        sessionId: r.session_id,
        connectionId: c.id,
        name: c.name,
        hostname: r.display || r.kind,
        status: "connected",
        kind: "local",
      });
      paneTabs.addTab(r.session_id, c.name);
      this.applyOpenHidden(c, r.session_id);
      if (!c.open_hidden) view.setTab("terminal");
      this.clearConnectError(c.id);
      return true;
    } catch (e) {
      this.recordFailure(c.id, e);
      return false;
    }
  }

  // Double-click / Enter on a tunnel: start it, or say it is already up.
  // Never stops it - a stray double-click must not drop a tunnel.
  private async startTunnelDefault(c: Connection, asked = false): Promise<boolean> {
    const t = tunnels.byConnection(c.id);
    if (t && tunnels.running(t)) {
      toast.info(`Tunnel ${c.name} is ${t.state} - click to open the Tunnels panel`, 3000, openTunnelsPanel);
      return true;
    }
    if (!(await tunnels.start(c.id, asked))) return false;
    toast.info(`Starting tunnel ${c.name}...`, 2500, openTunnelsPanel);
    return true;
  }

  // Right-click entries for tunnel connections, shown above the usual ones.
  // Tunnels in the selection get start/stop; "Open terminal" opens a shell
  // on a single tunnel connection, which the default action no longer does.
  // The services of one selected connection - VNC console, Database,
  // Kafka - for the tree's context menu. One list for the root-level and
  // the in-folder menus (Sidebar / TreeNode), which had drifted apart.
  serviceMenuItems(ids: string[]): MenuItem[] {
    if (ids.length !== 1) return [];
    const id = ids[0];
    const c = tree.connectionById(id);
    const items: MenuItem[] = [];
    if (c && c.protocol !== "local" && c.protocol !== "web" && !tree.isConnectionDisabled(id) && !tunnels.isTunnel(id)) {
      items.push({ label: "New session…", iconComponent: IconTerminal, onSelect: () => treeSessions.create(id) });
    }
    if (c?.overrides?.vnc_enabled) items.push({ label: "Open VNC console", iconComponent: IconMonitor, onSelect: () => this.openVncConnection(id) });
    items.push(...this.openMenuItems(id));
    if (c && (c.protocol === "ssh" || !c.protocol)) {
      if (!dbEnabledFor(c)) items.push({ label: "Add database…", iconComponent: IconDb, onSelect: () => void this.addDatabase(id) });
      if (!tree.isConnectionDisabled(id)) items.push({ label: "Check connection…", iconComponent: IconActivity, onSelect: () => void connectionCheck.open(id) });
    }
    return items;
  }

  // The connection's Services tab with the database switched on, ready to
  // fill in; nothing is stored before Save.
  async addDatabase(id: string) {
    if (!(await selection.selectConnection(id))) return;
    if (!(await treeSessions.release())) return;
    if (!(await view.forceEditorTab("db"))) return;
    treeSessions.selected = null; // its editor would stay in front
    if (serviceCards.folded.includes("db")) toggleCard("db");
    view.switchOnDb = id;
  }

  // A connection's databases and Kafka, for the context menu and the
  // editor header's Open button.
  openMenuItems(id: string): MenuItem[] {
    const c = tree.connectionById(id);
    const items: MenuItem[] = [];
    if (dbEnabledFor(c)) {
      const own = c?.overrides?.db_label || c?.overrides?.db_name || "";
      items.push({ label: `Open database ${own}`.trim(), iconComponent: IconDb, onSelect: () => this.openDb(id) });
      for (const t of dbTargetsFor(c)) {
        items.push({ label: `Open database ${t.name || t.database || ""}`.trim(), iconComponent: IconDb, onSelect: () => this.openDb(id, t.id) });
      }
    }
    if (kafkaEnabledFor(c)) items.push({ label: "Open Kafka", iconComponent: IconKafka, onSelect: () => this.openKafka(id) });
    return items;
  }

  tunnelMenuItems(ids: string[]): MenuItem[] {
    const tun = ids.map((id) => tunnels.byConnection(id)).filter((t) => !!t);
    if (tun.length === 0) return [];
    const items: MenuItem[] = [];
    const stopped = tun.filter((t) => !tunnels.running(t));
    const running = tun.filter((t) => tunnels.running(t));
    if (stopped.length > 0) {
      items.push({
        label: stopped.length > 1 ? `Start ${stopped.length} tunnels` : "Start tunnel",
        iconComponent: IconPlay,
        onSelect: () => void tunnels.startMany(stopped.map((t) => t.connection_id)),
      });
    }
    if (running.length > 0) {
      items.push({
        label: running.length > 1 ? `Stop ${running.length} tunnels` : "Stop tunnel",
        iconComponent: IconStop,
        onSelect: () => { for (const t of running) void tunnels.stop(t.connection_id); },
      });
    }
    const failed = tun.filter((t) => t.state === "error");
    if (failed.length > 0) {
      items.push({
        label: failed.length > 1 ? `Clear ${failed.length} tunnel errors` : "Clear tunnel error",
        iconComponent: IconX,
        onSelect: () => { for (const t of failed) void tunnels.stop(t.connection_id); },
      });
    }
    items.push({ label: "Show in Tunnels panel", iconComponent: IconTunnel, onSelect: openTunnelsPanel });
    if (ids.length === 1) {
      items.push({ label: "Open terminal", iconComponent: IconTerminal, onSelect: () => void this.connectOne(ids[0]) });
    }
    return items;
  }

  // Connect to many connections. Pushes a tab per success; failures
  // land in lastConnectError keyed by connectionID.
  connectMany(ids: string[]) {
    return openTogether(() => this.connectAll(ids));
  }
  private async connectAll(ids: string[]) {
    // Disabled connections in the selection are skipped, with one note.
    const off = ids.filter((id) => tree.isConnectionDisabled(id));
    if (off.length > 0) {
      ids = ids.filter((id) => !tree.isConnectionDisabled(id));
      toast.info(off.length > 1 ? `Skipped ${off.length} disabled connections` : `Skipped disabled ${tree.connectionById(off[0])?.name ?? "connection"}`, 4000);
    }
    if (ids.length === 0 || !(await askOpen(ids))) return;
    // Tunnels in the selection start in the tunnel manager; the rest open
    // terminals as before.
    const tunnelIds = ids.filter((id) => tunnels.isTunnel(id));
    for (const id of tunnelIds) void tunnels.start(id, true);
    if (tunnelIds.length > 0) {
      toast.info(
        tunnelIds.length > 1 ? `Starting ${tunnelIds.length} tunnels...` : "Starting tunnel...",
        2500, openTunnelsPanel,
      );
    }
    // Deduplicated: one attempt per host, and one tracking entry each.
    const conns = [...new Set(ids)]
      .filter((id) => !tunnels.isTunnel(id))
      .map((id) => tree.connectionById(id))
      .filter((c): c is Connection => !!c);
    if (conns.length === 0) return;
    // A large batch is easy to trigger by accident (Enter on a whole
    // folder of hosts), so confirm first past a threshold. Small batches
    // just go, with a toast so the user knows the connects are running in
    // the background rather than nothing having happened.
    await connectPrefs.load();
    if (conns.length > connectPrefs.get(BULK_CONFIRM_ABOVE)) {
      const ok = await showConfirm({
        title: "Connect to multiple hosts",
        message: `This will open ${conns.length} SSH connections at once. Continue?`,
        okLabel: `Connect ${conns.length}`,
      });
      if (!ok) return;
    }
    // One dialog for every unbound slot the batch needs; Cancel stops
    // the whole batch.
    if (!(await catalogBindGate(conns.map((c) => c.id)))) return;
    if (conns.length > 1) {
      toast.info(`Connecting to ${conns.length} connections in the background...`);
    }
    // Mark the SSH ones pending before the pool gates them, as
    // connectDynamicMany does: hosts waiting their turn show "Queued" and
    // can be cancelled before they reach the backend.
    const untrackers = new Map<string, () => void>();
    const ssh = conns.filter((c) => c.protocol !== "local" && c.protocol !== "web");
    const batch = this.openBatch(ssh.map((c) => c.id));
    for (const c of ssh) untrackers.set(c.id, this.trackConnect(c.id, "Queued"));
    let results: PromiseSettledResult<void>[];
    try {
      results = await runPooled(
      conns,
      connectPrefs.get(BULK_CONCURRENT),
      connectPrefs.get(BULK_STAGGER_MS),
      async (c) => {
        // Local-shell connections don't dial SSH; route them through the
        // local path (which adds its own session + tab).
        if (c.protocol === "local") {
          const ok = await this.connectLocal(c);
          if (!ok) throw new Error("local connect failed");
          return;
        }
        if (c.protocol === "web") return; // a bookmark, not a session
        // Same take-over offer as connectOne (the singleton dialog
        // serialises if several share a busy profile).
        const untrack = untrackers.get(c.id) ?? this.trackConnect(c.id);
        untrackers.delete(c.id);
        // Cancelled while it sat in the queue: never call the backend at all.
        if (this.leaveQueue(batch, c.id)) {
          untrack();
          return;
        }
        this.setConnectStage(c.id, "");
        let res;
        try {
          res = await withTakeover(() => api.sshConnect(c.id));
        } finally {
          untrack();
        }
        if (!res.ok && res.cancelled) return; // user declined - quiet skip
        if (!res.ok) {
          this.recordFailure(c.id, res.error);
          throw res.error;
        }
        const r = res.value;
        sessions.add({
          sessionId: r.session_id,
          connectionId: c.id,
          name: c.name,
          hostname: c.hostname,
          status: "connected",
        });
        paneTabs.addTab(r.session_id, c.name);
        this.clearConnectError(c.id);
      },
      );
    } finally {
      this.queuedBatches.delete(batch);
      for (const un of untrackers.values()) un();
    }
    if (results.some((r) => r.status === "fulfilled")) view.setTab("terminal");
  }

  // Bulk-connect dynamic entries (Ctrl-click + Enter, or
  // multi-select + Enter on a dynamic folder row). Same parallel
  // Promise.allSettled shape as connectMany so partial failures
  // don't block the rest.
  connectDynamicMany(targets: Array<{ folderId: string; entryId: string }>) {
    return openTogether(() => this.connectDynamicAll(targets));
  }
  private async connectDynamicAll(targets: Array<{ folderId: string; entryId: string }>) {
    // Disabled hosts are skipped, with one note.
    const off = targets.filter((t) => tree.isDynamicEntryDisabled(t.folderId, t.entryId));
    if (off.length > 0) {
      targets = targets.filter((t) => !tree.isDynamicEntryDisabled(t.folderId, t.entryId));
      toast.info(off.length > 1 ? `Skipped ${off.length} disabled hosts` : "Skipped a disabled host", 4000);
    }
    // Deduplicated: one attempt per host, and one tracking entry each.
    targets = targets.filter((t, i) => targets.findIndex((u) => u.entryId === t.entryId) === i);
    if (targets.length === 0) return;
    if (!(await askOpen(targets.map((t) => "dyn:" + t.entryId)))) return;
    await connectPrefs.load();
    if (targets.length > connectPrefs.get(BULK_CONFIRM_ABOVE)) {
      const ok = await showConfirm({
        title: "Connect to multiple hosts",
        message: `This will open ${targets.length} SSH connections at once. Continue?`,
        okLabel: `Connect ${targets.length}`,
      });
      if (!ok) return;
    }
    if (targets.length > 1) {
      toast.info(`Connecting to ${targets.length} connections in the background...`);
    }
    // Mark every target as pending BEFORE the pool gates them. Only
    // the configured number run at a time, so without this the hosts
    // waiting their turn showed no state at all - indistinguishable from
    // "the click did nothing", and with no Cancel to press either, since
    // they had not reached the backend yet.
    const untrackers = new Map<string, () => void>();
    // A cancel from an earlier batch must not silently skip a host the user
    // has just asked for again.
    const batch = this.openBatch(targets.map((t) => "dyn:" + t.entryId));
    for (const t of targets) {
      untrackers.set(t.entryId, this.trackConnect("dyn:" + t.entryId, "Queued"));
    }
    const releaseAll = () => {
      for (const un of untrackers.values()) un();
      untrackers.clear();
    };

    let results: PromiseSettledResult<void>[];
    try {
      results = await runPooled(
      targets,
      connectPrefs.get(BULK_CONCURRENT),
      connectPrefs.get(BULK_STAGGER_MS),
      async (t) => {
        // Reach into the cached entry to surface name + hostname
        // in the tab; the backend will resolve everything else.
        const entries = tree.dynamicEntries[t.folderId] ?? [];
        const meta = entries.find((e) => e.id === t.entryId);
        // Dynamic hosts route their first hop through the folder's
        // network profile too, so offer the same take-over. The dialog
        // is a singleton: if several targets share a busy profile the
        // first prompts and the rest await that one decision.
        const key = "dyn:" + t.entryId;
        const untrack = untrackers.get(t.entryId) ?? this.trackConnect(key);
        untrackers.delete(t.entryId);
        // Cancelled while it sat in the queue: never call the backend at all.
        if (this.leaveQueue(batch, key)) {
          untrack();
          return;
        }
        this.setConnectStage(key, "Connecting...");
        try {
          const res = await withTakeover(() => api.sshConnectDynamic(t.folderId, t.entryId));
          if (!res.ok && res.cancelled) return; // user declined - quiet skip
          if (!res.ok) {
            this.recordConnectError("dyn:" + t.entryId, res.error);
            throw res.error;
          }
          const r = res.value;
          sessions.add({
            sessionId: r.session_id,
            connectionId: "dyn:" + t.entryId,
            name: meta?.name ?? t.entryId,
            hostname: meta?.hostname ?? "",
            status: "connected",
          });
          paneTabs.addTab(r.session_id, meta?.name ?? t.entryId);
        } finally {
          untrack();
        }
      },
      );
    } finally {
      // Anything still queued when the pool unwinds (an early failure, or the
      // user cancelling the batch) must not be left marked in flight.
      this.queuedBatches.delete(batch);
      releaseAll();
    }
    if (results.some((r) => r.status === "fulfilled")) view.setTab("terminal");
  }

  // Open a VNC console tab for a saved connection. A connection pinned
  // from a Proxmox guest routes back through the Proxmox API (real
  // console); everything else uses generic VNC (direct or SSH-tunnelled).
  // We try the pinned-Proxmox path first and fall back on "not pinned".
  async openVncConnection(id: string, asked = false): Promise<boolean> {
    const c = tree.connectionById(id);
    if (!c) return false;
    if (this.refuseDisabled(id)) return false;
    if (!asked && !(await askOpen([id]))) { this.clearConnectError(id); return false; }
    if (!(await catalogBindGate([id]))) { this.clearConnectError(id); return false; }
    try {
      let vs: import("./api").VncSession;
      try {
        vs = await api.vncOpenPinnedProxmox(id);
      } catch {
        vs = await api.vncOpenConnection(id);
      }
      vncSessions.set(vs);
      sessions.add({
        sessionId: vs.session_id,
        connectionId: c.id,
        name: vs.title,
        hostname: c.hostname,
        kind: "vnc",
        status: "connecting",
      });
      paneTabs.addVncTab(vs.session_id, vs.title);
      view.setTab("terminal");
      return true;
    } catch (e) {
      toast.err(`VNC console failed: ${unwrapRaw(String((e as any)?.message ?? e))}`);
      return false;
    }
  }

  // Open a Database tab: the connection's own database (targetId "") or
  // one listed under it. A tab already open on it is brought forward. With
  // no login set, a login dialog asks for one (saved as a credential, or
  // used once).
  async openDb(id: string, targetId = "", asked = false): Promise<boolean> {
    const c = tree.connectionById(id);
    if (!c) return false;
    if (!(await catalogBindGate([id], "db:" + targetId))) { this.clearConnectError(id); return false; }
    const existing = sessions.tabs.find(
      (s) => s.kind === "db" && s.connectionId === id && (dbTabs.get(s.sessionId)?.target_id ?? "") === targetId,
    );
    if (existing) {
      const tab = paneTabs.tabs.find((t) => hasSession(t.root, existing.sessionId));
      if (tab) {
        paneTabs.activeTabId = tab.tabId;
        view.setTab("terminal");
        return true;
      }
    }
    // A tab opened before the connection was disabled is still brought
    // forward above; only a new session is refused.
    if (this.refuseDisabled(id)) return false;
    if (!asked && !(await askOpen([id]))) return false;
    const sid = await this.openDbSessionOnly(id, targetId, true);
    if (!sid) return false;
    paneTabs.addDbTab(sid, dbTabTitle(dbTabs.get(sid)));
    view.setTab("terminal");
    return true;
  }

  // The session half of openDb: opens the handle and registers the
  // session, no tab. Used by workspace / last-session restore too, which
  // do not ask for a login (interactive false).
  async openDbSessionOnly(id: string, targetId = "", interactive = false): Promise<string | null> {
    const c = tree.connectionById(id);
    if (!c) return null;
    try {
      let info: import("./api").DbHandleInfo;
      try {
        info = await api.dbOpen(id, targetId);
      } catch (e) {
        const msg = String((e as any)?.message ?? e);
        if (!interactive || !/needs a login/.test(msg)) throw e;
        const target = dbTargetsFor(c).find((t) => t.id === targetId);
        const label = target ? `${c.name} / ${target.name || target.database || "database"}` : c.name;
        const r = await askLogin({
          title: `Log in to ${label}`,
          message: "No database login is set for this connection.",
          canSkipSave: true,
          defaultName: `${label} database`,
        });
        if (!r) return null;
        if (r.save) {
          await api.dbSaveLogin(id, targetId, r.name, r.user, r.password);
          await Promise.all([tree.load(), credentials.load()]);
          info = await api.dbOpen(id, targetId);
        } else {
          info = await api.dbOpenWithLogin(id, targetId, r.user, r.password);
        }
      }
      this.addDbSession(info, c.hostname);
      return info.id;
    } catch (e) {
      toast.err(`Database: ${unwrapRaw(String((e as any)?.message ?? e))}`);
      return null;
    }
  }

  addDbSession(info: import("./api").DbHandleInfo, hostname: string) {
    dbTabs.set(info);
    sessions.add({
      sessionId: info.id,
      connectionId: info.connection_id,
      name: dbTabTitle(info),
      hostname: hostname || info.addr,
      kind: "db",
      status: "connecting",
    });
  }

  // Open a Kafka tab for a connection with Kafka enabled. A tab already open
  // on the same connection is brought forward instead of a second one.
  async openKafka(id: string, asked = false): Promise<boolean> {
    const c = tree.connectionById(id);
    if (!c) return false;
    if (!(await catalogBindGate([id], "kafka"))) { this.clearConnectError(id); return false; }
    const existing = sessions.tabs.find((s) => s.kind === "kafka" && s.connectionId === id);
    if (existing) {
      const tab = paneTabs.tabs.find((t) => hasSession(t.root, existing.sessionId));
      if (tab) {
        paneTabs.activeTabId = tab.tabId;
        view.setTab("terminal");
        return true;
      }
    }
    // As for a Database tab: an open one comes forward, a new one is refused.
    if (this.refuseDisabled(id)) return false;
    if (!asked && !(await askOpen([id]))) return false;
    const sid = await this.openKafkaSessionOnly(id);
    if (!sid) return false;
    paneTabs.addKafkaTab(sid, `${c.name} (Kafka)`);
    view.setTab("terminal");
    return true;
  }

  // The session half of openKafka: opens the handle and registers the
  // session, no tab. Used by workspace / last-session restore too.
  async openKafkaSessionOnly(id: string): Promise<string | null> {
    const c = tree.connectionById(id);
    if (!c) return null;
    try {
      const info = await api.kafkaOpen(id);
      this.addKafkaSession(info, c.hostname);
      return info.id;
    } catch (e) {
      toast.err(`Kafka: ${unwrapRaw(String((e as any)?.message ?? e))}`);
      return null;
    }
  }

  addKafkaSession(info: import("./api").KafkaClusterInfo, hostname: string) {
    kafkaTabs.set(info);
    sessions.add({
      sessionId: info.id,
      connectionId: info.connection_id,
      name: `${info.name} (Kafka)`,
      hostname: hostname || info.bootstrap.join(","),
      kind: "kafka",
      status: "connecting",
    });
  }

  // Open a VNC console tab for a Proxmox VM/LXC dynamic entry.
  async openVncProxmox(folderId: string, entryId: string): Promise<boolean> {
    const entries = tree.dynamicEntries[folderId] ?? [];
    const meta = entries.find((e) => e.id === entryId);
    // Same hint as a connect; the backend refuses it too.
    if (tree.isDynamicEntryDisabled(folderId, entryId)) {
      toast.info(tree.dynamicDisabledHint(meta?.name ?? "This host", folderId), 5000);
      return false;
    }
    if (!(await askOpen(["dyn:" + entryId]))) return false;
    try {
      const vs = await api.vncOpenProxmox(folderId, entryId);
      vncSessions.set(vs);
      sessions.add({
        sessionId: vs.session_id,
        connectionId: "dyn:" + entryId,
        name: vs.title,
        hostname: meta?.hostname ?? "",
        kind: "vnc",
        status: "connecting",
      });
      paneTabs.addVncTab(vs.session_id, vs.title);
      view.setTab("terminal");
      return true;
    } catch (e) {
      toast.err(`Proxmox console failed: ${unwrapRaw(String((e as any)?.message ?? e))}`);
      return false;
    }
  }

  async cloneConnection(id: string) {
    const cloned = await api.connectionsClone(id);
    if (!cloned) return;
    await tree.load();
    selection.selectConnection(cloned.id);
  }

  async launchExternal(id: string) {
    if (!(await askOpen([id]))) return;
    let kind = "windowsterminal";
    try {
      const saved = await api.settingsGet("external_terminal_kind");
      if (saved === "powershell" || saved === "cmd" || saved === "windowsterminal") {
        kind = saved;
      }
    } catch { /* default */ }
    try {
      await api.launchExternalTerminal(id, kind);
    } catch (e: any) {
      toast.err(`Open in external terminal failed: ${e?.message ?? String(e)}`);
    }
  }

  // Delete (key) on catalog rows: the same as their context menu. A
  // catalog record goes for everyone (writers, after the same confirm as
  // "Delete for everyone..."), one that left its catalog is deleted
  // locally; anything else is refused with what is wrong. True when the
  // selection held catalog rows (handled here, the local delete is not
  // run for any of them).
  private async deleteCatalogRows(kind: "connections" | "folders", ids: string[]): Promise<boolean> {
    const rows = ids.map((id) => (kind === "connections" ? tree.connectionById(id) : tree.folderById(id)))
      .filter((r): r is NonNullable<typeof r> => !!r && !!r.catalog_id);
    if (rows.length === 0) return false;
    if (ids.length > 1) {
      toast.info("Catalog records are deleted one at a time (Delete for everyone in their menu)", 8000);
      return true;
    }
    const r = rows[0] as { id: string; name: string; remote_uuid?: string | null; catalog_state?: string; folder_id?: string | null; parent_id?: string | null; catalog_writable?: boolean };
    const fail = (err: unknown) => toast.err("Delete: " + (err instanceof Error ? err.message : String(err)), 8000);
    if (r.catalog_state === "removed") {
      const ok = await showConfirm({ title: "Delete", message: `Delete "${r.name}"${kind === "folders" ? " and everything in it" : ""}? It left its catalog; your local settings on it go too.`, okLabel: "Delete", danger: true });
      if (ok) await api.catalogDeleteRemoved(kind, r.id).then(() => tree.load()).catch(fail);
      return true;
    }
    if (!r.remote_uuid) {
      toast.info(`"${r.name}" is the catalog's root folder; a catalog is removed under Settings - Catalogs`, 8000);
      return true;
    }
    const writable = kind === "folders"
      ? !!r.catalog_writable
      : !!(r.folder_id && tree.folderById(r.folder_id)?.catalog_writable);
    if (!writable || isMobile) {
      toast.info(`"${r.name}" comes from the catalog and you cannot delete it there`, 8000);
      return true;
    }
    let what = "";
    if (kind === "folders") {
      const under = (fid: string | null | undefined): boolean => {
        for (let f = fid ? tree.folderById(fid) : null, d = 0; f && d < 64; d++) {
          if (f.id === r.id) return true;
          f = f.parent_id ? tree.folderById(f.parent_id) : null;
        }
        return false;
      };
      const n = tree.connections.filter((c) => under(c.folder_id)).length;
      what = n ? ` with ${n} connection${n === 1 ? "" : "s"}` : "";
    }
    const ok = await showConfirm({ title: "Delete for everyone",
      message: kind === "folders"
        ? `Delete "${r.name}"${what} from the catalog? It goes for everyone with access, with everything in it, and your own settings on it go too.`
        : `Delete "${r.name}" from the catalog? It goes for everyone with access, with its forwards, and your own settings on it go too.`,
      okLabel: "Delete for everyone", danger: true });
    if (ok) await api.catalogDelete(kind, r.id, kind === "folders").then(() => tree.load()).catch(fail);
    return true;
  }

  async openDeleteConnections(ids: string[]) {
    if (await this.deleteCatalogRows("connections", ids)) return;
    const items = ids
      .map((id) => tree.connectionById(id))
      .filter((c): c is Connection => !!c)
      .map((c) => ({ kind: "connection" as const, name: c.name, detail: c.hostname, warn: tree.deleteWarn(c) }));
    this.deleteItems = items;
    this.deletePending = async () => {
      // The deleted item's editor goes without a prompt, and only when the
      // delete went through; a failure keeps the selection and its draft.
      const gone = await deleteEach(ids, (id) => api.connectionsDelete(id));
      await tree.load();
      selection.dropMissing(gone);
    };
  }

  async openDeleteFolders(selected: string[]) {
    if (await this.deleteCatalogRows("folders", selected)) return;
    // A subfolder of another selected folder goes with it (the DB
    // cascades): deleting it again would only report "not found".
    const ids = topLevelOnly(selected, (id) => tree.folderById(id)?.parent_id ?? null);
    const items: typeof this.deleteItems = [];
    for (const id of ids) collectFolderVictims(id, items);
    this.deleteItems = items;
    this.deletePending = async () => {
      const gone = await deleteEach(ids, (id) => api.foldersDelete(id));
      await tree.load();
      selection.dropMissing(gone);
    };
  }

  openDeleteCredentials(ids: string[]) {
    const items = ids
      .map((id) => credentials.byId(id))
      .filter((c): c is NonNullable<typeof c> => !!c)
      .map((c) => ({ kind: "credential" as const, name: c.name, detail: c.kind }));
    this.deleteItems = items;
    this.deletePending = async () => {
      const gone = await deleteEach(ids, (id) => api.credentialsDelete(id));
      await credentials.load();
      selection.dropMissing(gone);
    };
  }

  openDeleteCredFolders(selected: string[]) {
    // Same for credential folders: the backend cascades a subtree.
    const ids = topLevelOnly(selected, (id) => credentials.folders.find((f) => f.id === id)?.parent_id ?? null);
    const items: typeof this.deleteItems = [];
    for (const id of ids) collectCredFolderVictims(id, items);
    this.deleteItems = items;
    this.deletePending = async () => {
      // Backend cascades: credentials in the subtree go through the full
      // vault-cleanup path, subfolders via FK.
      const gone = await deleteEach(ids, (id) => api.credentialFoldersDelete(id));
      await credentials.load();
      selection.dropMissing(gone);
    };
  }

  async commitDelete() {
    const fn = this.deletePending;
    this.deletePending = null;
    this.deleteItems = [];
    if (fn) await fn();
  }
  cancelDelete() {
    this.deletePending = null;
    this.deleteItems = [];
  }

  // ----- Folder lifecycle (so context menus + DetailPane share one impl) -----
  async addSubfolderUnder(parentId: string | null) {
    const name = await showPrompt("Folder name?");
    if (!name?.trim()) return;
    try {
      const created: any = await api.foldersCreate({
        name: name.trim(),
        parentId: parentId ?? undefined,
      });
      await tree.load();
      if (created?.id) selection.select({ kind: "folder", id: created.id });
    } catch (e) { console.error("create folder:", e); }
  }

  // Remove one database row from a connection (tree menu, Delete on the
  // row): the connection and its other databases stay (App.DbRemove).
  async removeDbRow(connId: string, targetId: string) {
    const conn = tree.connectionById(connId);
    if (!conn) return;
    const rows = dbTreeRows(conn);
    const row = rows.find((r) => r.id === targetId);
    const label = row?.label ?? "database";
    const all = dbTargetsFor(conn);
    const listed = all.length;
    const from = all.find((t) => t.id === targetId)?.from ?? "";
    let message: string;
    if (targetId !== "" && from) {
      message = `"${label}" is listed by the folder ${from}, so it is only hidden on ${conn.name}: the folder and its other connections keep it, and "Show in tree" in the Database settings brings it back.`;
    } else if (targetId !== "") {
      message = `"${label}" leaves the databases of ${conn.name}. The connection and its other databases stay.`;
    } else if (listed > 0) {
      message = `"${label}" is hidden from the tree. The other databases of ${conn.name} stay; they keep taking its settings as their defaults, and "Show in tree" in the Database tab brings it back.`;
    } else {
      message = `The Database tab is turned off on ${conn.name}. The connection stays, and so do its database settings.`;
    }
    const ok = await showConfirm({ title: `Remove database "${label}"?`, message, okLabel: "Remove", danger: true });
    if (!ok) return;
    try {
      await api.dbRemove(connId, targetId);
      if (dbTabs.treeSelected?.connId === connId && dbTabs.treeSelected.id === targetId) dbTabs.treeSelected = null;
      await tree.load();
    } catch (e: any) {
      toast.err(`Remove database: ${e?.message ?? String(e)}`);
    }
  }

  async addConnectionUnder(folderId: string | null) {
    const name = await showPrompt("Connection name?");
    if (!name?.trim()) return;
    const host = await showPrompt("Hostname? (host, host:port or user@host:port)", { allowEmpty: true });
    if (host === null) return;
    const target = splitHostInput(host);
    try {
      const conn: any = await api.connectionsCreate({
        folderId: folderId ?? undefined,
        name: name.trim(),
        hostname: target.host,
        overrides: hostOverrides(target),
      });
      await tree.load();
      if (conn?.id) selection.select({ kind: "connection", id: conn.id });
    } catch (e) { console.error("create connection:", e); }
  }

  // Open a web bookmark: the backend picks the network profile's browser
  // (inherited like any setting) or the normal one.
  async openWeb(id: string, asked = false): Promise<boolean> {
    if (this.refuseDisabled(id)) return false;
    if (!asked && !(await askOpen([id]))) return false;
    try {
      await api.connectionOpenWeb(id);
      return true;
    } catch (e: any) {
      toast.err(e?.message ?? String(e));
      return false;
    }
  }

  // Create a web bookmark under a folder: a name and an address. It opens
  // through the folder's network profile, if it has one.
  async addWebConnectionUnder(folderId: string | null) {
    const url = await showPrompt("Web address? (opens through the folder's VPN, if it has one)", "https://");
    if (!url?.trim() || url.trim() === "https://") return;
    let fallback = url.trim();
    try { fallback = new URL(url.trim()).hostname || fallback; } catch { /* keep */ }
    const name = await showPrompt("Name?", fallback);
    if (!name?.trim()) return;
    try {
      const conn: any = await api.connectionsCreate({
        folderId: folderId ?? undefined,
        name: name.trim(),
        hostname: url.trim(),
        protocol: "web",
      });
      await tree.load();
      if (conn?.id) selection.select({ kind: "connection", id: conn.id });
    } catch (e) { console.error("create web bookmark:", e); }
  }

  // Create a local-shell connection under a folder (telnet / serial /
  // "claude" / any command). Name-only prompt; shell + command are set in
  // the editor.
  async addLocalConnectionUnder(folderId: string | null) {
    const name = await showPrompt("Local shell connection name?");
    if (!name?.trim()) return;
    try {
      const conn: any = await api.connectionsCreate({
        folderId: folderId ?? undefined,
        name: name.trim(),
        hostname: "",
        protocol: "local",
      });
      await tree.load();
      if (conn?.id) selection.select({ kind: "connection", id: conn.id });
    } catch (e) { console.error("create local connection:", e); }
  }

  async renameFolder(folderId: string) {
    const f = tree.folderById(folderId);
    if (!f) return;
    const next = await showPrompt("Rename folder", f.name);
    if (!next?.trim() || next.trim() === f.name) return;
    try {
      await api.foldersUpdate({ id: folderId, name: next.trim() });
      await tree.load();
    } catch (e) { console.error("rename folder:", e); }
  }
}

function collectDescendantFolderIds(id: string, out: Set<string>) {
  for (const sub of tree.childrenOf(id)) {
    out.add(sub.id);
    collectDescendantFolderIds(sub.id, out);
  }
}

function collectFolderVictims(
  folderId: string,
  out: Array<{ kind: "folder" | "connection" | "credentialFolder" | "credential"; name: string; detail?: string; warn?: string }>,
) {
  const f = tree.folderById(folderId);
  if (!f) return;
  // A catalog placed in this folder is not deleted: it goes back to the top
  // level (store.DeleteFolder releases it first).
  const childFolders = tree.childrenOf(folderId).filter((c) => !(c.catalog_id && !c.remote_uuid));
  const childConns = tree.connectionsIn(folderId);
  out.push({
    kind: "folder",
    name: f.name,
    detail: childFolders.length || childConns.length
      ? `${childFolders.length + childConns.length} item${
          childFolders.length + childConns.length === 1 ? "" : "s"
        } inside`
      : undefined,
  });
  for (const c of childConns) {
    out.push({ kind: "connection", name: c.name, detail: c.hostname, warn: tree.deleteWarn(c) });
  }
  for (const sub of childFolders) {
    collectFolderVictims(sub.id, out);
  }
}

// Mirrors collectFolderVictims for the credentials tree: the folder
// itself, every credential inside, then subfolders recursively - the
// exact list the backend cascade will delete.
function collectCredFolderVictims(
  folderId: string,
  out: Array<{ kind: "folder" | "connection" | "credentialFolder" | "credential"; name: string; detail?: string; warn?: string }>,
) {
  const f = credentials.folders.find((x) => x.id === folderId);
  if (!f) return;
  const childFolders = credentials.foldersIn(folderId);
  const childCreds = credentials.credsIn(folderId);
  const count = childFolders.length + childCreds.length;
  out.push({
    kind: "credentialFolder",
    name: f.name,
    detail: count ? `${count} item${count === 1 ? "" : "s"} inside` : undefined,
  });
  for (const c of childCreds) {
    out.push({ kind: "credential", name: c.name, detail: c.kind });
  }
  for (const sub of childFolders) {
    collectCredFolderVictims(sub.id, out);
  }
}

export const connectionActions = new ConnectionActionsStore();

// The Tunnels panel lives in the status bar; anything else opens it with
// this event (same pattern as "vault-unlock-now").
export function openTunnelsPanel() {
  window.dispatchEvent(new CustomEvent("open-tunnels-panel"));
}

function hasSession(n: PaneNode, sessionId: string): boolean {
  return n.kind === "pane" ? n.sessionId === sessionId : hasSession(n.a, sessionId) || hasSession(n.b, sessionId);
}
