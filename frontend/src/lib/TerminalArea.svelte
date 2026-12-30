<script lang="ts">
  import { sessions, paneTabs, view, drag, tree, closedTabs, mcpShared, mcpBridge, shareBridge, shareShared, tabSelection, type PaneNode as PaneNodeType, encodePaneLayout, decodePaneLayout } from "./stores.svelte";
  import { reopenLike } from "./treeSessions.svelte";
  import { api, type McpGrantLevel } from "./api";
  import { toast } from "./toast.svelte";
  import { errMsg } from "./connectErrors";
  import { unwrapRaw } from "./connectErrors";
  import GridPicker from "./GridPicker.svelte";
  import PaneNode from "./PaneNode.svelte";
  import ShareDialog from "./ShareDialog.svelte";
  import { projectTabs, realSessionIds } from "./shareProject";
  import { askShareMove } from "./shareAsk";
  import TcpdumpModal from "./TcpdumpModal.svelte";
  import LogTailModal from "./LogTailModal.svelte";
  import { tcpdump } from "./tcpdumpStore.svelte";
  import { logtail } from "./logtailStore.svelte";
  import { broadcast } from "./broadcast.svelte";
  import { recording } from "./recording.svelte";
  import { connectionActions } from "./connectionActions.svelte";
  import { IconBroadcast, IconFolder, IconBot, IconHost, IconCopy, IconWorkspace, IconPopOut, IconSplitH, IconSplitV, IconX, IconGlobe, IconPlay, IconStop, IconExternalLink, IconEyeOff, IconPencil, IconSave, IconUpload, IconDownload, IconRefresh } from "./iconMap";
  import { fleet } from "./fleetStore.svelte";
  import { workspaces, workspaceColor } from "./workspaces.svelte";
  import { confirmModal } from "./confirmModal.svelte.ts";
  import { quickConnect, isQuickId } from "./quickConnect.svelte";
  import { mcpLevelTitle } from "./mcpLevel";
  import Icon from "./Icon.svelte";
  import BroadcastManager from "./BroadcastManager.svelte";
  import { setTabDetachDragImage } from "./dragImage";
  import { detachTabsToWindow, askDropDrafts, draftsIn } from "./detachTabs";
  import { onMount, onDestroy } from "svelte";
  import { EventsOn } from "./wailsRuntime";
  import { reconstructTabFromPayload, acceptTabDrag, TAB_DRAG_TYPE } from "./tabTransfer";
  import { appPrefs } from "./appPrefs.svelte";
  import { showPrompt } from "./promptModal.svelte.ts";
  import { focusActivePane } from "./paneFocus";
  import { reopenLocalShell } from "./sessionSpec";
  import { dismiss } from "./dismiss";
  import { newTabActions } from "./newTabActions.svelte.ts";
  import { endSession, kafkaEnabledFor, kafkaListenSummary, kafkaTabs } from "./kafkaState.svelte";
  import { IconKafka, IconDb } from "./iconMap";
  import { dbEnabledFor, dbTabs, dbTabTitle } from "./dbState.svelte";
  import { termProgress, foldProgress } from "./termProgress.svelte";
  let broadcastManagerOpen = $state(false);
  let shareDialogOpen = $state(false);
  // The ShareDialog defaults its tab selection to the ACTIVE tab, so switch to
  // the right-clicked tab first, then open.
  function openShareDialog(tabId: string) {
    paneTabs.activateTab(tabId);
    shareDialogOpen = true;
  }
  // Loud indicator: a control guest on the currently-visible tab means someone
  // can type here right now. The pulsing red tab badge covers other tabs; this
  // banner makes the active one impossible to forget.
  const activeTabHasControlGuest = $derived(
    paneTabs.activeTabId ? tabHasControlGuest(paneTabs.activeTabId) : false,
  );

  // Tell guests when the host switches tabs, so a following guest tracks it.
  // Fires for every share that includes the newly-active tab, with the tab's
  // index within that share (guests may share a subset in a different order).
  $effect(() => {
    const tabId = paneTabs.activeTabId;
    if (!tabId || !shareBridge.enabled) return;
    for (const { shareId, index } of shareShared.shareIndexFor(tabId)) {
      api.shareSetActiveTab(shareId, index).catch(() => {});
    }
  });
  async function stopAllShares() {
    try {
      for (const s of (await api.shareActive()) ?? []) await api.shareStop(s.share_id);
    } catch { /* ignore */ }
  }

  // Re-project one share's current tabs and push the update to guests. Called
  // when a shared tab's layout changes (on-the-fly split) or a tab is added.
  async function resyncShare(shareId: string) {
    const tabIds = shareShared.tabsOf(shareId);
    const chosen = paneTabs.tabs.filter((t) => tabIds.includes(t.tabId));
    if (chosen.length === 0) {
      // Its tabs went into others that are not shared: nothing is left that
      // guests should see. In a window of their own they stay shared.
      const here = new Set(realSessionIds(paneTabs.tabs));
      if (shareShared.realIdsFor(shareId).some((id) => here.has(id))) {
        await api.shareStop(shareId).then(() => toast.info("Sharing stopped: the shared tab is part of another one now.", 6000), (e) => toast.err(errMsg(e)));
      }
      return;
    }
    // Carry the existing slot assignment so sessions keep their slots (their
    // guest streams aren't disrupted, and the backend routing stays in sync).
    const proj = projectTabs(chosen, (sid) => {
      const s = sessions.tabs.find((x) => x.sessionId === sid);
      return s?.name ?? s?.hostname ?? sid;
    }, shareShared.slotMapFor(shareId));
    const activeIdx = Math.max(0, chosen.findIndex((t) => t.tabId === paneTabs.activeTabId));
    shareShared.recordShare(shareId, realSessionIds(chosen), chosen.map((t) => t.tabId), proj.slotByReal);
    try {
      await api.shareUpdate(shareId, {
        bind_ip: "", port: 0, level: "read", scrollback: false,
        active_tab: activeIdx, tabs_blob: proj.tabsBlob, sessions: proj.sessions,
      });
    } catch { /* ignore */ }
  }

  // Auto-sync: re-push every active share when the pane layout changes (a
  // split, a pane close, ungroup, pop). We watch paneTabs.layoutVersion - a
  // counter bumped on every structural mutation - rather than diffing tree
  // signatures, which didn't fire reliably. Debounced so a drag-resize (which
  // does NOT bump layoutVersion) or a rapid sequence collapses to one push. The
  // first observation is skipped: ShareStart's manifest already has the current
  // layout, so only real subsequent changes resync.
  let lastLayoutVersion = -1;
  let resyncTimer: ReturnType<typeof setTimeout> | undefined;
  $effect(() => {
    const v = paneTabs.layoutVersion;
    if (!shareBridge.enabled) { lastLayoutVersion = v; return; }
    if (shareShared.activeShareTabs().length === 0) { lastLayoutVersion = v; return; }
    if (lastLayoutVersion === -1) { lastLayoutVersion = v; return; } // first pass
    if (v === lastLayoutVersion) return;
    lastLayoutVersion = v;
    clearTimeout(resyncTimer);
    resyncTimer = setTimeout(() => {
      for (const { shareId } of shareShared.activeShareTabs()) resyncShare(shareId);
    }, 250);
  });

  function addTabToShare(tabId: string, shareId: string) {
    const tab = paneTabs.tabs.find((t) => t.tabId === tabId);
    if (!tab) return;
    shareShared.addTabToShare(shareId, tabId, realSessionIds([tab]));
    resyncShare(shareId);
  }
  // Shares that DON'T already include a given tab (for the "add to share" menu).
  function sharesWithoutTab(tabId: string): { shareId: string; label: string }[] {
    return shareShared.activeShareTabs()
      .filter((sh) => !sh.tabIds.includes(tabId))
      .map((sh) => ({ shareId: sh.shareId, label: sh.tabIds.length + " tab(s)" }));
  }

  function tabSessionIdArr(tabId: string): string[] {
    const tab = paneTabs.tabs.find((t) => t.tabId === tabId);
    if (!tab) return [];
    const ids: string[] = [];
    function walk(node: PaneNodeType) {
      if (node.kind === "pane") ids.push(node.sessionId);
      else { walk(node.a); walk(node.b); }
    }
    walk(tab.root);
    return ids;
  }

  function tabBroadcastState(tabId: string): "none" | "partial" | "all" {
    const ids = tabSessionIdArr(tabId);
    if (ids.length === 0) return "none";
    const inSet = ids.filter((s) => broadcast.hasInAnyGroup(s)).length;
    if (inSet === 0) return "none";
    if (inSet === ids.length) return "all";
    return "partial";
  }

  // Distinct group names every session inside the tab belongs to.
  // Lets the tab chip show 'BC: ops, dr' when the user wires the
  // same pane into more than the default group. Default group
  // ("") renders as "default".
  function tabBroadcastGroups(tabId: string): string[] {
    const ids = tabSessionIdArr(tabId);
    const seen = new Set<string>();
    const out: string[] = [];
    for (const sid of ids) {
      for (const g of broadcast.groupsOf(sid)) {
        if (seen.has(g)) continue;
        seen.add(g);
        out.push(g === "" ? "default" : g);
      }
    }
    return out;
  }

  // Recording acts on the tab's active pane - per-session, not
  // per-tab, because split panes are independent PTYs with their
  // own output streams (and their own .cast files).
  function tabActiveSessionId(tabId: string): string | null {
    return paneTabs.activePane(tabId)?.sessionId ?? null;
  }

  function tabRecordingCount(tabId: string): number {
    return tabSessionIdArr(tabId).filter((sid) => recording.isRecording(sid)).length;
  }

  // Any pane in this tab shared with the LLM (MCP bridge)?
  function tabHasSharedSession(tabId: string): boolean {
    return tabSessionIdArr(tabId).some((sid) => mcpShared.has(sid));
  }
  // The RISKIEST grant level across this tab's panes, so a collapsed tab
  // shows the same colour the pane header would. Ordered read < read-run <
  // yolo; "" when nothing in the tab is shared.
  function tabGrantLevel(tabId: string): string {
    let best = "";
    for (const sid of tabSessionIdArr(tabId)) {
      const lvl = mcpShared.levelOf(sid);
      if (lvl === "read-run-yolo") return lvl;
      if (lvl === "read-run") best = lvl;
      else if (lvl === "read" && best === "") best = lvl;
    }
    return best;
  }
  // Any pane in this tab has a browser guest attached?
  function tabHasGuest(tabId: string): boolean {
    return tabSessionIdArr(tabId).some((sid) => shareShared.has(sid));
  }
  // ...and can any of them type (control)? Drives the louder badge.
  function tabHasControlGuest(tabId: string): boolean {
    return tabSessionIdArr(tabId).some((sid) => shareShared.isControlled(sid));
  }

  function tabAddAllToBroadcast(tabId: string) {
    for (const sid of tabSessionIdArr(tabId)) broadcast.add(sid);
  }

  function tabRemoveAllFromBroadcast(tabId: string) {
    for (const sid of tabSessionIdArr(tabId)) broadcast.remove(sid);
  }

  // Is this capture's session on the currently-active tab? Used to hide
  // a capture overlay belonging to a background tab. Plain function (not
  // reactive $derived) so reading it inside the host {#each} doesn't
  // weave extra reactive edges that can feed a render loop.
  function tcpdumpOnActiveTab(sessionId: string): boolean {
    return paneTabs.findTabForSession(sessionId)?.tabId === paneTabs.activeTabId;
  }

  // Open the running capture in its own top-level window and mark it detached
  // so the main window stops mounting its own modal for it (the capture lives
  // on the backend and both windows re-attach via the snapshot watermark). If
  // the window fails to open, leave the modal as-is.
  async function detachLogtail(sessionId: string) {
    try {
      await api.windowOpenLogtail(sessionId);
      logtail.detach(sessionId);
    } catch (e) {
      console.error("detach logtail:", e);
    }
  }

  async function closeTab(tabId: string) {
    if (paneTabs.closing.has(tabId)) return;
    const tab = paneTabs.tabs.find((t) => t.tabId === tabId);
    if (!tab) return;
    const root = tab.root;
    const sessionsToKill = new Set<string>();
    function collect(node: typeof root) {
      if (node.kind === "pane") sessionsToKill.add(node.sessionId);
      else { collect(node.a); collect(node.b); }
    }
    collect(root);
    const shown = [...sessionsToKill];
    // A session shown in another tab too (panes split into tabs) goes on there,
    // unless that one is on its way out as well.
    paneTabs.closing.add(tabId);
    for (const t of paneTabs.tabs) {
      if (!paneTabs.closing.has(t.tabId)) for (const sid of tabSessionIdArr(t.tabId)) sessionsToKill.delete(sid);
    }
    // Snapshot reopenable connections before we kill anything, those that
    // go on in another tab included: Ctrl+Shift+T is about this tab. Only
    // SSH sessions are reopenable - local shells lose their identity
    // (PID) on disconnect. Order follows tree-walk so reopen recreates
    // panes left-to-right roughly matching the original.
    const reopenIds: string[] = [];
    const reopenTs: string[] = [];
    for (const sid of shown) {
      const sess = sessions.tabs.find((s) => s.sessionId === sid);
      // Quick connects are left out: they are deliberately not saved, and
      // reopen dials by saved connection id.
      if (sess && sess.kind !== "local" && sess.kind !== "kafka" && sess.kind !== "db" && sess.connectionId && !isQuickId(sess.connectionId)) {
        reopenIds.push(sess.connectionId);
        reopenTs.push(sess.terminalSessionId ?? "");
      }
    }
    if (reopenIds.length > 0) {
      closedTabs.push({
        title: tab.title,
        connectionIds: reopenIds,
        terminalSessionIds: reopenTs,
        groupName: tab.groupName,
        groupColor: tab.groupColor,
        closedAt: Date.now(),
      });
    }
    // First, or a reconnect that succeeds now renames what is being closed.
    for (const sid of sessionsToKill) sessions.detachEvents(sid);
    for (const sid of sessionsToKill) {
      const sess = sessions.tabs.find((s) => s.sessionId === sid);
      // Closing the tab kills these sessions, so tear down any background
      // capture for them (the overlay is window-level now, keyed by
      // sessionId - it won't unmount just because the pane tree did).
      tcpdump.close(sid);
      logtail.close(sid);
      try {
        await endSession(sid, sess?.kind);
      } catch {}
      sessions.remove(sid);
    }
    paneTabs.removeTab(tabId);
    paneTabs.closing.delete(tabId);
    if (paneTabs.tabs.length === 0) view.setTab("connections");
    // Focus follows the tab promoted to active (mirrors autoCloseSession).
    else focusActivePane();
  }

  function tabTitle(tabId: string): string {
    const tab = paneTabs.tabs.find((t) => t.tabId === tabId);
    if (!tab) return "?";
    // A name the user typed outranks the generated one. Without this the
    // rename only reached the window title, which reads `title` directly,
    // while the bar kept rebuilding the label from the live pane names.
    if (tab.titleCustom && tab.title) return tab.title;
    const segs = tabSegments(tabId);
    if (segs.length === 0) return tab.title;
    const fmt = (s: TabSeg) => s.name + (s.kind === "sftp" ? " (sftp)" : "");
    if (segs.length <= 3) return segs.map(fmt).join(" | ");
    return segs.slice(0, 2).map(fmt).join(" | ") + ` +${segs.length - 2}`;
  }

  // Richer per-pane segments - same data tabTitle uses, but kept as
  // structured objects so the tab label can render an SFTP icon
  // instead of a textual '(sftp)' suffix in the visible UI. tabTitle
  // still falls back to the string form for the window title bar
  // and for ARIA labels.
  type TabSeg = { name: string; kind: "terminal" | "sftp" };
  function tabSegments(tabId: string): TabSeg[] {
    const tab = paneTabs.tabs.find((t) => t.tabId === tabId);
    if (!tab) return [];
    const segs: TabSeg[] = [];
    function collect(node: PaneNodeType) {
      if (node.kind === "pane") {
        const s = sessions.tabs.find((s) => s.sessionId === node.sessionId);
        if (s) {
          const kind: "terminal" | "sftp" = (node as any).view === "sftp" ? "sftp" : "terminal";
          segs.push({ name: s.name, kind });
        }
      } else {
        collect(node.a);
        collect(node.b);
      }
    }
    collect(tab.root);
    return segs;
  }

  // Drag-out-of-window: open a detached window when the user releases
  // the tab outside the WebView2 window. Disabled in detached windows
  // (we don't want detached→detached chains).
  const isDetachedWindow = new URLSearchParams(window.location.search).has("detached");
  // The original tabId from the main window - used as the window name key
  // ("detached-<detachedTabKey>"). A fresh tabId is generated when the
  // detached window reconstructs its pane tree, so we must NOT use t.tabId
  // when registering the pending drag; we need the original key instead.
  const detachedTabKey = new URLSearchParams(window.location.search).get("detached") ?? "";
  // This window's own backend name, for "Send to window" routing.
  const selfWindowName = isDetachedWindow ? `detached-${detachedTabKey}` : "main";
  let sendTargets = $state<{ name: string; label: string }[]>([]);
  let draggingTabId: string | null = null;
  // Tab that was focused when a tab drag started, and whether we swapped
  // focus away from it to expose a drop target. Restored on a cancelled
  // drag so an aborted gesture doesn't silently change which tab you are
  // looking at.
  let dragFocusRestore: string | null = null;
  // Per-tab reorder hint shown while the user drags a tab over
  // another tab's label. side === "left" draws a thin bar on the
  // left edge of the hovered tab, "right" on its right edge.
  let tabReorderIndicator = $state<{ tabId: string; side: "left" | "right" } | null>(null);

  let ctxMenu = $state<{ tabId: string; x: number; y: number } | null>(null);
  let ctxMenuEl = $state<HTMLDivElement | null>(null);

  function openCtxMenu(e: MouseEvent, tabId: string) {
    refreshSendTargets();
    e.preventDefault();
    // Right-clicking a tab OUTSIDE the current selection acts on that tab
    // alone - the selection is dropped rather than silently retargeting the
    // menu at tabs the user is no longer pointing at.
    if (!tabSelection.has(tabId)) tabSelection.clear();
    ctxMenu = { tabId, x: e.clientX, y: e.clientY };
    // Position is corrected after the menu renders and its real size is
    // known - the entry count varies (bulk section, share targets, window
    // list), so there is no fixed height to subtract up front.
    queueMicrotask(clampCtxMenu);
  }

  // ---------- workspace frames ----------

  // Tabs in the bar, in order. A run of tabs that share an open workspace is
  // drawn as one frame: a label in front, a border around the run.
  const visTabs = $derived(paneTabs.tabs.filter((t) => !t.hidden));

  // The workspace a tab is framed by, or null. A stale id (workspace deleted
  // since the tab was restored) draws no frame.
  function frameOf(t: { workspaceId?: string } | undefined): string | null {
    const id = t?.workspaceId;
    return id && workspaces.byId(id) ? id : null;
  }

  function tabFrame(tabId: string): string | null {
    return frameOf(paneTabs.tabs.find((x) => x.tabId === tabId));
  }

  let wsMenu = $state<{ id: string; x: number; y: number } | null>(null);
  let wsLabelDropHover = $state<string | null>(null);
  // A tab hovering the left edge of a workspace label goes in front of the
  // workspace, outside it - the only way to put a tab first when a
  // workspace starts the bar. The rest of the label still adds to it.
  let wsLabelEdge = $state<string | null>(null);
  function onLabelEdge(e: DragEvent): boolean {
    const r = (e.currentTarget as HTMLElement).getBoundingClientRect();
    return e.clientX < r.left + Math.max(6, r.width * 0.35);
  }

  // Dragging a workspace label moves the whole workspace: its tabs as one
  // block, in their order. Not a tab drag (drag.tabId stays empty), so the
  // panes offer no split zones.
  let draggingWs = $state<string | null>(null);
  function wsTabIds(ws: string): string[] {
    return paneTabs.tabs.filter((t) => t.workspaceId === ws).map((t) => t.tabId);
  }
  // The tab a block dropped on `t` goes in front of: next to t, or past the
  // whole workspace t belongs to, so another workspace is never split.
  function wsAnchor(t: { tabId: string; workspaceId?: string }, onLeft: boolean): string | null {
    const tabs = paneTabs.tabs;
    const other = frameOf(t);
    if (other) {
      const ids = wsTabIds(other);
      if (onLeft) return ids[0];
      const lastIdx = tabs.findIndex((x) => x.tabId === ids[ids.length - 1]);
      return tabs[lastIdx + 1]?.tabId ?? null;
    }
    if (onLeft) return t.tabId;
    const idx = tabs.findIndex((x) => x.tabId === t.tabId);
    return tabs[idx + 1]?.tabId ?? null;
  }
  function moveWsBlock(ws: string, before: string | null) {
    const ids = wsTabIds(ws);
    if (before && ids.includes(before)) return;
    for (const id of ids) paneTabs.moveTabBefore(id, before);
  }
  // A workspace label dropped outside the window takes the whole
  // workspace to a new window, the way a tab is torn off.
  function endWsDrag(e?: DragEvent) {
    const ws = draggingWs;
    if (e && ws && !isDetachedWindow) {
      const outside = e.clientX < 0 || e.clientX > window.innerWidth || e.clientY < 0 || e.clientY > window.innerHeight;
      if (outside) {
        const tabs = paneTabs.tabs.filter((t) => t.workspaceId === ws);
        void detachTabsToWindow(tabs, e.screenX, e.screenY).then((moved) => {
          if (moved && workspaces.activeId === ws) workspaces.activeId = null;
        }).catch(console.error);
      }
    }
    draggingWs = null;
    tabReorderIndicator = null;
    wsLabelEdge = null;
    wsLabelDropHover = null;
  }

  function openWsMenu(e: MouseEvent, id: string) {
    e.preventDefault();
    e.stopPropagation();
    wsMenu = { id, x: e.clientX, y: e.clientY };
  }

  async function wsSave(id: string) {
    const w = workspaces.byId(id);
    wsMenu = null;
    if (!w) return;
    try {
      await workspaces.overwrite(w.id, w.name);
      toast.ok(`Saved "${w.name}"`);
    } catch (e: any) {
      toast.err(`Save failed: ${e?.message ?? e}`);
    }
  }

  // Frame membership follows the drop target: dropped onto a framed tab it
  // joins that frame, onto an unframed tab it leaves its frame. Both frames
  // touched get the unsaved marker; saving stays an explicit step.
  function adoptFrame(tabId: string, target: string | null) {
    const prev = paneTabs.tabs.find((x) => x.tabId === tabId)?.workspaceId ?? null;
    if (prev === target) return;
    paneTabs.setWorkspace([tabId], target ?? undefined);
    workspaces.markDirty(prev, target);
    if (target) workspaces.offerSave(target, [tabId]);
  }

  // "New workspace from N tabs": the chosen tabs only, the rest stay as they
  // are. Reusing a name asks before replacing that workspace.
  async function newWorkspaceFromTabs(tabId: string) {
    const ids = ctxTargets(tabId);
    const name = (await showPrompt(ids.length > 1 ? `Workspace name for ${ids.length} tabs?` : "Workspace name?"))?.trim();
    if (!name) return;
    const existing = workspaces.findByName(name);
    if (existing) {
      const r = await confirmModal.show({
        title: "Overwrite workspace",
        message: `"${existing.name}" already exists. Replace it with the ${ids.length === 1 ? "selected tab" : `${ids.length} selected tabs`}?`,
        okLabel: "Overwrite",
      });
      if (!r.ok) return;
    }
    try {
      await workspaces.saveTabsAs(existing?.name ?? name, ids, existing?.id);
      tabSelection.clear();
      toast.ok(`Saved workspace "${existing?.name ?? name}"`);
    } catch (e: any) {
      toast.err(`Save failed: ${e?.message ?? e}`);
    }
  }

  function moveIntoFrame(tabIds: string[], id: string | undefined) {
    const before = new Set(tabIds.map((x) => paneTabs.tabs.find((t) => t.tabId === x)?.workspaceId));
    paneTabs.moveToWorkspace(tabIds, id);
    workspaces.markDirty(id, ...before);
    if (id) workspaces.offerSave(id, tabIds);
  }

  // Closing a frame whose tabs changed since the last save asks first, with
  // saving pre-ticked: the frame is gone after the close, so an unsaved
  // change cannot be saved later.
  async function wsClose(id: string) {
    wsMenu = null;
    const w = workspaces.byId(id);
    if (w && workspaces.dirty[id]) {
      const r = await confirmModal.show({
        title: `Close workspace "${w.name}"?`,
        message: "Tabs were added to or removed from this workspace since it was last saved.",
        okLabel: "Close",
        checkboxLabel: "Save changes to the workspace first",
        checked: true,
      });
      if (!r.ok) return;
      if (r.checked) {
        try {
          await workspaces.overwrite(w.id, w.name);
        } catch (e: any) {
          toast.err(`Save failed, workspace left open: ${e?.message ?? e}`);
          return;
        }
      }
    }
    await workspaces.close(id, closeTab);
  }

  // ---------- new-tab ("+") menu ----------

  // The "+" offers the two ways to start a tab. Connect comes first: this
  // is an SSH client, and a local shell is the secondary case - hence a
  // menu rather than a button that spawns a shell on sight.
  let newTabMenu = $state<{ x: number; y: number } | null>(null);
  let newTabMenuEl = $state<HTMLDivElement | null>(null);

  function openNewTabMenu(e: MouseEvent) {
    // Ctrl/middle click skips the menu and goes straight to a local shell,
    // the way a browser's "+" opens a tab without asking. Middle click is
    // button 1; browsers fire auxclick for it, not click.
    if (e.ctrlKey || e.metaKey || e.button === 1) {
      e.preventDefault();
      newTabActions.openLocalShell?.();
      return;
    }
    const r = (e.currentTarget as HTMLElement).getBoundingClientRect();
    // Anchored under the button rather than at the pointer: the button has
    // a fixed place in the strip, so the menu should too.
    newTabMenu = { x: r.left, y: r.bottom + 2 };
    queueMicrotask(clampNewTabMenu);
  }

  function closeNewTabMenu() {
    newTabMenu = null;
  }

  // Same treatment as the tab context menu - see clampCtxMenu.
  function clampNewTabMenu() {
    if (!newTabMenuEl || !newTabMenu) return;
    const pad = 8;
    const r = newTabMenuEl.getBoundingClientRect();
    let { x, y } = newTabMenu;
    if (x + r.width + pad > window.innerWidth) x = Math.max(pad, window.innerWidth - r.width - pad);
    if (y + r.height + pad > window.innerHeight) y = Math.max(pad, window.innerHeight - r.height - pad);
    if (x !== newTabMenu.x || y !== newTabMenu.y) newTabMenu = { x, y };
  }

  // Keep the menu inside the window: flip it left/up when it would overflow,
  // and clamp so it can never start off-screen. Pairs with a max-height in
  // CSS, which makes an over-tall menu scroll instead of running off the
  // bottom edge.
  function clampCtxMenu() {
    if (!ctxMenuEl || !ctxMenu) return;
    const pad = 8;
    const r = ctxMenuEl.getBoundingClientRect();
    let { x, y } = ctxMenu;
    if (x + r.width + pad > window.innerWidth) x = Math.max(pad, x - r.width);
    if (y + r.height + pad > window.innerHeight) y = Math.max(pad, window.innerHeight - r.height - pad);
    if (x !== ctxMenu.x || y !== ctxMenu.y) ctxMenu = { ...ctxMenu, x, y };
  }

  // Tabs a context-menu action applies to: the whole selection when the
  // right-clicked tab is part of it, otherwise just that tab.
  // Short display name for a tab, for the context-menu heading.
  function tabLabel(tabId: string): string {
    const t = paneTabs.tabs.find((x) => x.tabId === tabId);
    const title = t?.title ?? "tab";
    return title.length > 24 ? title.slice(0, 23) + "…" : title;
  }

  function ctxTargets(tabId: string): string[] {
    if (tabSelection.size > 1 && tabSelection.has(tabId)) {
      return tabSelection.ordered(paneTabs.tabs.map((t) => t.tabId));
    }
    return [tabId];
  }

  // Every session id across the targeted tabs, de-duplicated.
  function ctxTargetSessions(tabId: string): string[] {
    const out = new Set<string>();
    for (const id of ctxTargets(tabId)) {
      for (const sid of tabSessionIdArr(id)) out.add(sid);
    }
    return [...out];
  }

  // Fold the selected tabs into one tab laid out as a grid. Destructive in the
  // sense that N tabs become 1 (no sessions are closed - each keeps its own
  // pane), and there is no undo, so it confirms first.
  // Tabs waiting to be merged, while the grid picker is open.
  let gridPickerIds = $state<string[] | null>(null);

  function bulkMergeIntoGrid(tabId: string) {
    const ids = ctxTargets(tabId);
    if (ids.length < 2) return;
    gridPickerIds = ids;
  }

  async function applyGridMerge(cols: number, rows: number) {
    const ids = gridPickerIds;
    gridPickerIds = null;
    if (!ids) return;
    // The first one keeps its tab, and with it its guests.
    const keep = ids.find((id) => paneTabs.tabs.some((t) => t.tabId === id && !t.locked));
    if (keep && !(await askShareMove(keep, ids))) return;
    tabSelection.clear();
    paneTabs.mergeTabsIntoGrid(ids, cols, rows);
  }

  function bulkHideTabs(tabId: string) {
    const ids = ctxTargets(tabId);
    tabSelection.clear();
    for (const id of ids) paneTabs.setHidden(id, true);
  }

  function bulkAddToBroadcast(tabId: string) {
    for (const sid of ctxTargetSessions(tabId)) broadcast.add(sid);
    tabSelection.clear();
  }

  function bulkRemoveFromBroadcast(tabId: string) {
    for (const sid of ctxTargetSessions(tabId)) broadcast.remove(sid);
    tabSelection.clear();
  }

  // Connected SSH sessions among the targeted tabs: what Upload / Download
  // can use (they go over each session's own SFTP, no new login).
  function ctxSshSessions(tabId: string, connectedOnly: boolean): string[] {
    return ctxTargetSessions(tabId).filter((sid) => {
      const s = sessions.tabs.find((x) => x.sessionId === sid);
      return s && (s.kind ?? "ssh") === "ssh" && (!connectedOnly || s.status === "connected");
    });
  }

  function bulkTransfer(tabId: string, tool: "upload" | "download") {
    const sids = ctxSshSessions(tabId, true);
    tabSelection.clear();
    if (sids.length === 0) {
      toast.err("No connected SSH session among the selected tabs");
      return;
    }
    fleet.show({
      tool,
      ids: sids.map((sid) => `session:${sid}`),
      label: `${sids.length} open session${sids.length === 1 ? "" : "s"}`,
    });
  }

  function bulkReconnect(tabId: string) {
    const sids = ctxSshSessions(tabId, false);
    tabSelection.clear();
    void connectionActions.reconnectSessions(sids);
  }

  async function bulkCloseTabs(tabId: string) {
    // Snapshot first: closeTab mutates paneTabs.tabs, so iterating the live
    // selection while closing would skip tabs.
    const ids = ctxTargets(tabId);
    tabSelection.clear();
    for (const id of ids) await closeTab(id);
  }

  // Every shown tab, or all but one. Hidden ones stay: hiding means "keep it
  // running".
  async function closeAllTabs(keep?: string) {
    const ids = visTabs.map((t) => t.tabId).filter((id) => id !== keep);
    if (!ids.length) return;
    const n = (count: number, what: string) => `${count} ${what}${count === 1 ? "" : "s"}`;
    const staying = new Set(paneTabs.tabs.filter((t) => !ids.includes(t.tabId)).flatMap((t) => tabSessionIdArr(t.tabId)));
    const live = [...new Set(ids.flatMap(tabSessionIdArr))].filter((sid) => !staying.has(sid)).filter((sid) => {
      const s = sessions.tabs.find((x) => x.sessionId === sid);
      // A Kafka or Database tab in red still holds its consumers and queries.
      return !!s && s.status !== "disconnected" && (s.status !== "error" || s.kind === "kafka" || s.kind === "db");
    }).length;
    const whole = workspaces.list.filter((w) => {
      const own = workspaces.tabsOf(w.id);
      return own.length > 0 && own.every((t) => ids.includes(t.tabId));
    });
    const unsaved = whole.filter((w) => workspaces.dirty[w.id]);
    if (live || unsaved.length) {
      const parts: string[] = [];
      if (live) parts.push(`${n(live, "open session")} will be ended.`);
      if (unsaved.length) parts.push(`Changes not saved in ${unsaved.map((w) => `"${w.name}"`).join(", ")} are lost.`);
      if (paneTabs.hiddenCount) parts.push(`${n(paneTabs.hiddenCount, "hidden tab")} will stay open.`);
      const r = await confirmModal.show({ title: `Close ${n(ids.length, "tab")}?`, message: parts.join(" "), okLabel: "Close" });
      if (!r.ok) return;
    }
    tabSelection.clear();
    // A whole workspace closes as one: its tabs going one by one would count
    // as changes to it.
    for (const w of whole) {
      // One that got another tab while the question stood is no longer whole.
      if (workspaces.tabsOf(w.id).every((t) => ids.includes(t.tabId))) await workspaces.close(w.id, closeTab);
    }
    for (const id of ids) await closeTab(id);
  }
  onMount(() => {
    const mine = () => void closeAllTabs();
    newTabActions.closeAll = mine;
    return () => { if (newTabActions.closeAll === mine) newTabActions.closeAll = null; };
  });

  async function bulkShareLlm(tabId: string, level: McpGrantLevel) {
    const sids = ctxTargetSessions(tabId);
    tabSelection.clear();
    let ok = 0;
    const marked: string[] = [];
    for (const sid of sids) {
      const sess = sessions.tabs.find((x) => x.sessionId === sid);
      // Only connected SSH sessions can be shared; skip the rest quietly
      // rather than failing the whole batch on one local shell.
      if (!sess || sess.status !== "connected" || sess.kind === "local" || sess.kind === "vnc") continue;
      try {
        // A marked one is shared on its own, where the app asks.
        const marks = await api.mcpSessionMarked(sid);
        if (marks) { marked.push(`${sess.name} (${marks})`); continue; }
        await api.mcpShareSession(sid, level, "");
        ok++;
      } catch { /* keep going */ }
    }
    if (marked.length) toast.info(`Not shared, marked: ${marked.join(", ")}. Share it from its own pane if you mean to.`, 8000);
    if (ok > 0) toast.ok(`Shared ${ok} session${ok === 1 ? "" : "s"} with the LLM`);
    else if (!marked.length) toast.err("No connected SSH session to share");
  }

  // Drop selected ids for tabs that no longer exist (closed here, detached to
  // another window, or moved). Without this a stale id would silently shrink
  // every later bulk action's target count.
  $effect(() => {
    tabSelection.prune(paneTabs.tabs.map((t) => t.tabId));
  });

  function closeCtxMenu() { ctxMenu = null; }

  // First connectionId we can find in a tab's pane tree. Tabs almost
  // always have a single connection across all panes (SFTP shares the
  // session with its terminal sibling), so picking the first leaf is
  // the right default.
  function tabConnectionId(tabId: string): string | null {
    const t = paneTabs.tabs.find((x) => x.tabId === tabId);
    if (!t) return null;
    let id: string | null = null;
    function walk(n: PaneNodeType) {
      if (id) return;
      if (n.kind === "pane") {
        const s = sessions.tabs.find((x) => x.sessionId === n.sessionId);
        if (s) id = s.connectionId;
      } else { walk(n.a); walk(n.b); }
    }
    walk(t.root);
    return id;
  }

  // The tab's connection icon (custom image / built-in named icon), so
  // the tab bar shows the same glyph as the tree row. Returns null for
  // local shells and dynamic-inventory tabs (no stored connection) - the
  // caller falls back to the default terminal glyph.
  function tabIconFor(tabId: string): { imageId: string | null; name: string | null; color: string | null } | null {
    const cid = tabConnectionId(tabId);
    if (!cid || cid.startsWith("dyn:")) return null;
    const c = tree.connectionById(cid);
    if (!c) return null;
    return {
      imageId: c.icon_image_id ?? null,
      name: c.icon_name ?? null,
      color: c.icon_color ?? null,
    };
  }

  // Returns the tab's connection id IF that connection has VNC enabled
  // and the tab isn't already a VNC console - so a right-click on an SSH
  // tab of a VNC-capable host can open the desktop. null otherwise.
  // The first pane of a tab that is a quick connect (not saved), if any.
  function tabQuickSession(tabId: string): string | null {
    const t = paneTabs.tabs.find((x) => x.tabId === tabId);
    if (!t) return null;
    let found: string | null = null;
    function walk(n: PaneNodeType) {
      if (found) return;
      if (n.kind === "pane") {
        const s = sessions.tabs.find((x) => x.sessionId === n.sessionId);
        if (s && isQuickId(s.connectionId)) found = s.sessionId;
      } else { walk(n.a); walk(n.b); }
    }
    walk(t.root);
    return found;
  }

  // The tab's connection id when it has Kafka enabled and the tab is not
  // already its Kafka tab - so a right-click on a broker host's terminal can
  // open the cluster.
  function tabKafkaConnId(tabId: string): string | null {
    const cid = tabConnectionId(tabId);
    if (!cid || cid.startsWith("dyn:")) return null;
    const sid = tabPrimarySession(tabId)?.sessionId;
    if (sessions.tabs.find((s) => s.sessionId === sid)?.kind === "kafka") return null;
    return kafkaEnabledFor(tree.connectionById(cid)) ? cid : null;
  }

  // The same for the Database tab.
  function tabDbConnId(tabId: string): string | null {
    const cid = tabConnectionId(tabId);
    if (!cid || cid.startsWith("dyn:")) return null;
    const sid = tabPrimarySession(tabId)?.sessionId;
    if (sessions.tabs.find((s) => s.sessionId === sid)?.kind === "db") return null;
    return dbEnabledFor(tree.connectionById(cid)) ? cid : null;
  }

  function tabVncConnId(tabId: string): string | null {
    const tab = paneTabs.tabs.find((t) => t.tabId === tabId);
    if (!tab || tab.locked) return null; // locked = already a VNC tab
    const cid = tabConnectionId(tabId);
    if (!cid || cid.startsWith("dyn:")) return null;
    return tree.connectionById(cid)?.overrides?.vnc_enabled ? cid : null;
  }

  // For a Proxmox dynamic-inventory tab (connectionId "dyn:<entryId>"),
  // resolve the folder + entry so the tab right-click can open the
  // guest's noVNC console. Proxmox guests get a console by default - no
  // per-connection enable, since the API gives us one for free. Returns
  // {folderId, entryId} or null.
  function tabProxmoxConsole(tabId: string): { folderId: string; entryId: string } | null {
    const tab = paneTabs.tabs.find((t) => t.tabId === tabId);
    if (!tab || tab.locked) return null;
    const cid = tabConnectionId(tabId);
    if (!cid || !cid.startsWith("dyn:")) return null;
    const entryId = cid.slice(4);
    for (const [folderId, entries] of Object.entries(tree.dynamicEntries)) {
      const e = entries.find((x) => x.id === entryId);
      if (!e) continue;
      const provider = tree.dynamicFolders[folderId]?.provider;
      if (provider === "proxmox" && (e.kind === "guest_vm" || e.kind === "guest_lxc")) {
        return { folderId, entryId };
      }
      return null;
    }
    return null;
  }

  function tabSessionIds(tabId: string): string {
    const tab = paneTabs.tabs.find((t) => t.tabId === tabId);
    if (!tab) return "";
    const ids: string[] = [];
    function walk(node: PaneNodeType) {
      if (node.kind === "pane") ids.push(node.sessionId);
      else { walk(node.a); walk(node.b); }
    }
    walk(tab.root);
    return ids.join(",");
  }

  function tabLayoutBlob(tabId: string): string {
    const tab = paneTabs.tabs.find((t) => t.tabId === tabId);
    return tab ? encodePaneLayout(tab) : "";
  }

  // Detach a tab, or the whole multi-selection it is part of, into one new
  // window (at the drag's end point when given).
  async function detachTab(tabId: string, screenX = 0, screenY = 0, targets?: string[]) {
    const tabs = (targets ?? ctxTargets(tabId))
      .map((id) => paneTabs.tabs.find((t) => t.tabId === id))
      .filter((t): t is NonNullable<typeof t> => !!t);
    tabSelection.clear();
    try {
      await detachTabsToWindow(tabs, screenX, screenY);
    } catch (e) {
      console.error("detach failed", e);
    }
  }


  // Drag gestures out of this detached window (WindowStartTabDrag) that
  // the main window may still claim, drag id -> local tab id. Not just
  // the last one: a second drag can start before the main window has
  // rebuilt the first, whose tab must still leave here when it is done.
  const outstandingDrags = new Map<string, string>();
  // The drag in flight now (its dragend reads it).
  let detachedDragId = "";
  // The main window's single-tab drag in flight (WindowStartTabDragFrom).
  let mainDragId = "";
  let lastDragId = ""; // the last one offered to other windows
  let dragDrafts: string[] = []; // unsaved files in the tab being dragged

  async function onTabBarDrop(e: DragEvent) {
    if (isDetachedWindow) return;
    e.preventDefault();
    if (draggingWs) {
      moveWsBlock(draggingWs, null);
      endWsDrag();
      return;
    }
    // A tab of this window dropped on the empty part of the bar: to the end,
    // out of any workspace frame.
    if (drag.tabId && paneTabs.tabs.some((t) => t.tabId === drag.tabId)) {
      const id = drag.tabId;
      paneTabs.moveTabBefore(id, null);
      adoptFrame(id, null);
      drag.end(true);
      draggingTabId = null;
      if (dragFocusRestore) {
        paneTabs.activateTab(dragFocusRestore);
        dragFocusRestore = null;
      }
      return;
    }
    // Takes any drop, not only the tab type (App.svelte handles that one
    // window-wide), in case a WebView ever drops the custom type across
    // windows. App's handler must not see it again.
    e.stopPropagation();
    await acceptTabDrag();
  }

  // ----- "Send to window" (cross-monitor tab move, no new window) -----

  // Load the list of other open windows this tab can be sent to. Called when
  // the context menu opens so it's fresh.
  async function refreshSendTargets() {
    try { sendTargets = (await api.windowListTargets(selfWindowName)) ?? []; }
    catch { sendTargets = []; }
  }

  // Send a tab to another open window: register the payload, tell the target
  // to claim it, then remove the tab locally. The session stays alive.
  async function sendTabToWindow(tabId: string, targetName: string) {
    if (!(await askDropDrafts(paneTabs.tabs.filter((t) => t.tabId === tabId)))) return;
    const sids = tabSessionIds(tabId);
    const layout = tabLayoutBlob(tabId);
    // Use the detached window's original key when we're a detached window, so
    // the target reconstructs the right pane tree; else the live tabId.
    const key = isDetachedWindow ? detachedTabKey : tabId;
    try {
      await api.windowSendTab(selfWindowName, targetName, key, sids, layout);
      // Remove the tab from THIS window without disconnecting its sessions -
      // the target now owns them. removeTab keeps the pool intact.
      paneTabs.removeTab(tabId);
      if (paneTabs.tabs.length === 0 && isDetachedWindow) {
        // A detached window that just gave away its only tab should close.
        await api.windowCloseSelf(selfWindowName);
      }
    } catch (e) {
      console.warn("send tab to window failed", e);
    }
  }

  // Receive a tab sent to this window from another one. The backend emits
  // window_receive_tab globally with the intended target's name; only that
  // window claims the pending payload.
  let unsubReceive: (() => void) | null = null;
  let unsubLogtailRedock: (() => void) | null = null;
  onMount(() => {
    // The main window takes these in App.svelte (mounted with no tabs).
    if (isDetachedWindow) unsubReceive = EventsOn("window_receive_tab", async (data: any) => {
      if ((data?.target ?? "") !== selfWindowName) return;
      try {
        const p = await api.windowAcceptTabDrag();
        if (p) await reconstructTabFromPayload(p);
      } catch { /* nothing pending */ }
    });
    // A detached log-tail window closed - the backend stops the stream and
    // fires this; drop the entry entirely (no lingering chip / green blink).
    unsubLogtailRedock = EventsOn("logtail_closed", (data: any) => {
      const sid = data?.session_id;
      if (sid) logtail.close(sid);
    });
    // The main window claimed a tab dragged out of this one: it is gone
    // from here, and an emptied window closes. Sessions stay connected
    // (WindowAcceptTabDrag moved them to the main window).
    unsubAccepted = EventsOn("tab_drag_accepted", async (data: any) => {
      const tabId = outstandingDrags.get(data?.drag_id ?? "");
      if (tabId === undefined) return;
      outstandingDrags.delete(data.drag_id);
      paneTabs.removeTab(tabId);
      if (isDetachedWindow && paneTabs.tabs.length === 0) await api.windowCloseSelf(selfWindowName);
    });
    // A tab dragged here from another window (the main one or another
    // detached window) is claimed on drop anywhere in this window. The
    // main window does this in App.svelte.
    if (isDetachedWindow) {
      const foreign = (e: DragEvent) => !drag.tabId && !!e.dataTransfer?.types.includes(TAB_DRAG_TYPE);
      const over = (e: DragEvent) => {
        if (!foreign(e)) return;
        e.preventDefault();
        if (e.dataTransfer) e.dataTransfer.dropEffect = "move";
      };
      const drop = (e: DragEvent) => {
        if (!foreign(e)) return;
        e.preventDefault();
        e.stopPropagation();
        void acceptTabDrag(selfWindowName);
      };
      window.addEventListener("dragover", over, true);
      window.addEventListener("drop", drop, true);
      unsubForeignDrop = () => {
        window.removeEventListener("dragover", over, true);
        window.removeEventListener("drop", drop, true);
      };
    }
  });
  let unsubAccepted: (() => void) | null = null;
  let unsubForeignDrop: (() => void) | null = null;
  onDestroy(() => { unsubReceive?.(); unsubLogtailRedock?.(); unsubAccepted?.(); unsubForeignDrop?.(); });

  // The session that the tab's active pane (or first leaf) points at.
  // Duplicate keys off the SESSION, not a tree lookup: a tab can be a
  // local shell (saved or ad-hoc) or a dynamic-inventory host, none of
  // which resolve through tree.connectionById - the old code silently
  // returned for those, which is why Duplicate "sporadically" did nothing.
  function tabPrimarySession(tabId: string) {
    const t = paneTabs.tabs.find((x) => x.tabId === tabId);
    if (!t) return null;
    let sid: string | null = null;
    function walk(n: PaneNodeType) {
      if (sid) return;
      if (n.kind === "pane") sid = n.sessionId;
      else { walk(n.a); walk(n.b); }
    }
    walk(t.root);
    if (!sid) return null;
    return sessions.tabs.find((x) => x.sessionId === sid) ?? null;
  }

  async function duplicateTab(tabId: string) {
    const sess = tabPrimarySession(tabId);
    if (!sess) return;
    try {
      // Local shell: a saved local connection re-runs its command; an
      // ad-hoc shell (no connection) re-spawns the same shell kind.
      if (sess.kind === "local") {
        const r = await reopenLocalShell(sess);
        paneTabs.addTab(r.sessionId, r.name);
        return;
      }
      // SSH: re-dial what the session is connected to. sshReopen takes a
      // saved connection, "dyn:<entry>" and "quick:<id>" alike, and the
      // name / host come off the session, so a dropped session duplicates
      // as well as a live one.
      if (!sess.connectionId) return;
      const r = await reopenLike(sess);
      sessions.add({
        sessionId: r.session_id,
        connectionId: sess.connectionId,
        name: r.name,
        hostname: sess.hostname,
        terminalSessionId: r.terminalSessionId,
        status: "connected",
      });
      paneTabs.addTab(r.session_id, r.name);
    } catch (e) {
      console.error("duplicate tab failed", e);
      toast.err(`Duplicate failed: ${unwrapRaw(String((e as any)?.message ?? e))}`);
    }
  }

  function tabIsGrouped(tabId: string): boolean {
    const tab = paneTabs.tabs.find((t) => t.tabId === tabId);
    return tab?.root.kind === "split";
  }

  function currentGroup(tabId: string): string | undefined {
    return paneTabs.tabs.find((t) => t.tabId === tabId)?.groupName;
  }

  // Rename a tab. The title is otherwise derived from the connection, which
  // is no help when half a dozen tabs are all called "WSL" - the point of
  // this is telling those apart.
  //
  // A renamed tab keeps its name across a restart and inside a saved
  // workspace: TabSpec carries `title`, and the restore path only falls back
  // to the session name when the saved title is empty.
  //
  // Blank is treated as cancel rather than "revert to the automatic name":
  // showPrompt collapses an empty submit to null, the same value it returns
  // for cancel, so the two cannot be told apart here (see the note in
  // setTabGroupName).
  async function renameTab(tabId: string) {
    const t = paneTabs.tabs.find((x) => x.tabId === tabId);
    if (!t) return;
    const name = await showPrompt("Tab name?", t.title ?? "");
    if (name === null) return;
    const trimmed = name.trim();
    if (!trimmed) return;
    paneTabs.setTitle(tabId, trimmed, true);
  }

  async function setTabGroupName(tabId: string) {
    const cur = currentGroup(tabId);
    // showPrompt collapses an empty submit to null, the same value it returns
    // for cancel (fine for its other 27 callers, where blank means "never
    // mind"). Here blank is a real instruction - clear the group - so it can't
    // be told apart, and "empty to clear" silently did nothing. Ask for the
    // explicit word instead of changing the shared helper's contract.
    const name = await showPrompt(
      cur ? `Group name? (type "-" to remove this tab from "${cur}")` : "Group name?",
      cur ?? "",
    );
    if (name === null) return;
    const trimmed = name.trim();
    if (!trimmed || trimmed === "-") {
      paneTabs.setGroup(tabId, undefined, undefined);
      return;
    }
    // Pick a color from a tiny palette - same hash → same colour, so
    // tabs with the same group name match without the user picking.
    const PALETTE = ["var(--blue)", "var(--green)", "var(--yellow)", "var(--peach)", "var(--mauve)", "var(--teal)", "var(--pink)"];
    let h = 0;
    for (let i = 0; i < trimmed.length; i++) h = (h * 31 + trimmed.charCodeAt(i)) >>> 0;
    paneTabs.setGroup(tabId, trimmed, PALETTE[h % PALETTE.length]);
  }

  function tabStatus(tabId: string): { color: string; hint: string; isClosed: boolean } {
    const tab = paneTabs.tabs.find((t) => t.tabId === tabId);
    if (!tab) return { color: "var(--overlay0)", hint: "?", isClosed: true };
    const root = tab.root;
    const ids: string[] = [];
    function collect(node: typeof root) {
      if (node.kind === "pane") ids.push(node.sessionId);
      else { collect(node.a); collect(node.b); }
    }
    collect(root);
    const ss = ids.map((id) => sessions.tabs.find((s) => s.sessionId === id)).filter(Boolean) as any[];
    if (ss.length === 0) return { color: "var(--overlay0)", hint: "no session", isClosed: true };
    if (ss.some((s) => s.status === "error")) return { color: "var(--red)", hint: "error", isClosed: false };
    if (ss.some((s) => s.status === "disconnected")) return { color: "var(--overlay0)", hint: "disconnected", isClosed: true };
    if (ss.some((s) => s.status === "connecting")) return { color: "var(--yellow)", hint: "connecting", isClosed: false };
    return { color: "var(--green)", hint: "connected", isClosed: false };
  }

  // Progress a program in the tab reports with OSC 9;4 (Claude Code,
  // winget, ...), folded over the tab's live panes. A disconnected pane is
  // left out: a session that dropped mid-run never sends the "done" that
  // clears it, and its stale spinner would hide nothing but mislead.
  function liveSessionIds(tabId: string): string[] {
    return tabSessionIdArr(tabId).filter((sid) => {
      const st = sessions.tabs.find((s) => s.sessionId === sid)?.status;
      return st !== undefined && st !== "disconnected";
    });
  }
  function tabProgress(tabId: string) {
    return foldProgress(liveSessionIds(tabId).map((sid) => termProgress.get(sid)));
  }
  function tabFinished(tabId: string): "done" | "error" | undefined {
    let out: "done" | "error" | undefined;
    for (const sid of tabSessionIdArr(tabId)) {
      const f = termProgress.finishedOf(sid);
      if (f === "error") return f;
      if (f) out = f;
    }
    return out;
  }
  function progressHint(p: { state: string; pct: number }): string {
    switch (p.state) {
      case "normal": return `Working: ${p.pct}%`;
      case "error": return `Reported an error (${p.pct}%)`;
      case "paused": return "Paused";
      default: return "Working";
    }
  }
  // Looking at a tab is what clears its "finished" mark, including a run
  // that ends while the tab is already in front.
  $effect(() => {
    const id = paneTabs.activeTabId;
    if (!id) return;
    const sids = tabSessionIdArr(id);
    if (sids.some((sid) => termProgress.finishedOf(sid))) termProgress.ack(sids);
  });

  // The Kafka consumers running in a tab: how many topics it listens to, how
  // many failed, and the tooltip listing them.
  function tabKafkaListen(tabId: string) {
    const tab = paneTabs.tabs.find((t) => t.tabId === tabId);
    if (!tab) return null;
    const ids: string[] = [];
    function collect(node: PaneNodeType) {
      if (node.kind === "pane") ids.push(node.sessionId);
      else { collect(node.a); collect(node.b); }
    }
    collect(tab.root);
    const sum = kafkaListenSummary(ids);
    return sum.running + sum.failed > 0 ? sum : null;
  }

  // Resolved color tag for the tab. Picks the first pane's connection
  // color; mixed tabs (e.g. terminal + SFTP for the same conn) trivially
  // agree, and the rare "split panes from two different connections"
  // case is fine to just take the first.
  function tabColor(tabId: string): string {
    const tab = paneTabs.tabs.find((t) => t.tabId === tabId);
    if (!tab) return "";
    let connId: string | null = null;
    function walk(node: PaneNodeType) {
      if (connId) return;
      if (node.kind === "pane") {
        const s = sessions.tabs.find((x) => x.sessionId === node.sessionId);
        if (s) connId = s.connectionId;
      } else { walk(node.a); walk(node.b); }
    }
    walk(tab.root);
    if (!connId) return "";
    return tree.resolveColorForConnection(connId);
  }

  // Tick once every 30s so tabUptimeLabel re-evaluates. Reactive
  // through nowTick; cheap because formatUptime is O(1) per tab.
  let nowTick = $state(Date.now());
  $effect(() => {
    if (!appPrefs.tabTimer) return;
    const h = setInterval(() => { nowTick = Date.now(); }, 30_000);
    return () => clearInterval(h);
  });

  // Returns the earliest connectedAt across all sessions in a tab -
  // i.e. the oldest still-live connection. Multi-pane tabs show the
  // longest uptime so a freshly-split window doesn't reset the
  // displayed value.
  function tabUptimeLabel(tabId: string): string {
    const ids = tabSessionIdArr(tabId);
    let earliest = Number.POSITIVE_INFINITY;
    for (const sid of ids) {
      const s = sessions.tabs.find((t) => t.sessionId === sid);
      if (!s || s.status !== "connected" || !s.connectedAt) continue;
      if (s.connectedAt < earliest) earliest = s.connectedAt;
    }
    if (!isFinite(earliest)) return "";
    const dt = Math.max(0, nowTick - earliest);
    const sec = Math.floor(dt / 1000);
    if (sec < 60) return `${sec}s`;
    const min = Math.floor(sec / 60);
    if (min < 60) return `${min}m`;
    const hr = Math.floor(min / 60);
    if (hr < 24) return `${hr}h${min % 60}m`;
    const day = Math.floor(hr / 24);
    return `${day}d${hr % 24}h`;
  }
</script>

<!-- svelte-ignore a11y_no_static_element_interactions -->
<div
  class="area"
  ondragover={(e) => {
    // While a tab drag is in flight from within the app, preventDefault
    // everywhere inside the window so the OS stops painting the
    // "no-drop" forbidden-circle cursor on top of every non-drop area.
    // Specific drop targets (tabbar, panes) already preventDefault on
    // their own - this is the fallback for the rest of the surface.
    if (draggingTabId) e.preventDefault();
  }}
>
  <!-- svelte-ignore a11y_no_static_element_interactions -->
  <div class="tabbar"
    ondragover={(e) => { if (!isDetachedWindow) e.preventDefault(); }}
    ondrop={(e: DragEvent) => onTabBarDrop(e)}
  >
    {#if paneTabs.hiddenCount > 0}
      <!-- Always visible while anything is hidden: a running session that has
           vanished from the UI with no trace is worse than a crowded bar. -->
      <button
        class="hidden-chip"
        title="{paneTabs.hiddenCount} hidden tab{paneTabs.hiddenCount === 1 ? '' : 's'} still running - click to show them"
        onclick={() => paneTabs.unhideAll()}
      >
        <IconEyeOff size={12} />
        <span>{paneTabs.hiddenCount}</span>
      </button>
    {/if}
    {#each visTabs as t, i (t.tabId)}
      {@const active = paneTabs.activeTabId === t.tabId}
      {@const ws = frameOf(t)}
      {@const wsEnd = !!ws && frameOf(visTabs[i + 1]) !== ws}
      {#if ws && frameOf(visTabs[i - 1]) !== ws}
        {@const w = workspaces.byId(ws)}
        <button
          class="ws-frame-label"
          class:compact={workspaces.compactLabels}
          class:drop-hover={wsLabelDropHover === ws}
          class:dragging={draggingWs === ws}
          style:--ws-color={workspaceColor(ws)}
          title="Workspace {w?.name}{workspaces.dirty[ws] ? ' (unsaved changes)' : ''} - click for save / close, drag to move the whole workspace, drop a tab here to add it (on the left edge: in front of it, outside)"
          onclick={(e) => openWsMenu(e, ws)}
          oncontextmenu={(e) => openWsMenu(e, ws)}
          draggable={!isDetachedWindow}
          ondragstart={(e: DragEvent) => {
            e.stopPropagation();
            draggingWs = ws;
            try {
              e.dataTransfer?.setData("application/x-ssh-tool-workspace", ws);
              if (e.dataTransfer) e.dataTransfer.effectAllowed = "move";
            } catch { /* ignore */ }
          }}
          ondragend={(e: DragEvent) => endWsDrag(e)}
          ondragover={(e: DragEvent) => {
            if (draggingWs) {
              if (draggingWs === ws) return;
              e.preventDefault();
              e.stopPropagation();
              // Left half: in front of this workspace; right half: after it.
              const r = (e.currentTarget as HTMLElement).getBoundingClientRect();
              const onLeft = e.clientX < r.left + r.width / 2;
              const ids = wsTabIds(ws);
              wsLabelEdge = onLeft ? ws : null;
              tabReorderIndicator = onLeft ? null : { tabId: ids[ids.length - 1], side: "right" };
              return;
            }
            if (!drag.tabId) return;
            e.preventDefault();
            e.stopPropagation();
            const edge = onLabelEdge(e);
            wsLabelEdge = edge ? ws : null;
            wsLabelDropHover = edge ? null : ws;
          }}
          ondragleave={() => {
            if (wsLabelDropHover === ws) wsLabelDropHover = null;
            if (wsLabelEdge === ws) wsLabelEdge = null;
          }}
          ondrop={(e: DragEvent) => {
            if (draggingWs) {
              if (draggingWs === ws) return;
              e.preventDefault();
              e.stopPropagation();
              const r = (e.currentTarget as HTMLElement).getBoundingClientRect();
              const first = paneTabs.tabs.find((x) => x.workspaceId === ws);
              if (first) moveWsBlock(draggingWs, wsAnchor(first, e.clientX < r.left + r.width / 2));
              endWsDrag();
              return;
            }
            if (!drag.tabId) return;
            e.preventDefault();
            e.stopPropagation();
            const edge = onLabelEdge(e);
            wsLabelDropHover = null;
            wsLabelEdge = null;
            const firstOfFrame = visTabs.find((x) => x.workspaceId === ws && x.tabId !== drag.tabId);
            if (firstOfFrame) paneTabs.moveTabBefore(drag.tabId, firstOfFrame.tabId);
            adoptFrame(drag.tabId, edge ? null : ws);
            tabReorderIndicator = null;
            drag.end(true);
            draggingTabId = null;
            if (dragFocusRestore) {
              paneTabs.activateTab(dragFocusRestore);
              dragFocusRestore = null;
            }
          }}
        >
          {#if wsLabelEdge === ws}<span class="ws-edge-bar"></span>{/if}
          <IconWorkspace size={11} />
          {#if !workspaces.compactLabels}<span>{w?.name}</span>{/if}
          {#if workspaces.dirty[ws]}<span class="ws-dirty"></span>{/if}
        </button>
      {/if}
      {@const st = tabStatus(t.tabId)}
      {@const tagCol = tabColor(t.tabId)}
      {@const segs = tabSegments(t.tabId)}
      <div
        class="tab"
        class:active
        class:multi-selected={tabSelection.has(t.tabId)}
        class:closed={st.isClosed}
        class:tagged={!!tagCol}
        class:ws-in={!!ws}
        class:ws-end={wsEnd}
        style:--tag-color={tagCol || "transparent"}
        style:--ws-color={ws ? workspaceColor(ws) : null}
        role="listitem"
        ondragenter={() => {
          // While dragging another tab, hovering this tab's label
          // activates it - so the user can do "grab A, hover B,
          // drop onto B's pane to merge" without first clicking B
          // (which would lose the drag).
          if (!drag.tabId || drag.tabId === t.tabId) return;
          if (paneTabs.activeTabId === t.tabId) return;
          paneTabs.activateTab(t.tabId);
        }}
        ondragover={(e: DragEvent) => {
          if (draggingWs) {
            if (t.workspaceId === draggingWs) return;
            e.preventDefault();
            e.stopPropagation();
            const rect = (e.currentTarget as HTMLElement).getBoundingClientRect();
            const onLeft = e.clientX < rect.left + rect.width / 2;
            // Over another workspace the block lands at that workspace's
            // edge; show the bar there.
            const other = frameOf(t);
            const ids = other ? wsTabIds(other) : [];
            const at = other ? (onLeft ? ids[0] : ids[ids.length - 1]) : t.tabId;
            wsLabelEdge = other && onLeft ? other : null;
            tabReorderIndicator = other && onLeft ? null : { tabId: at, side: onLeft ? "left" : "right" };
            return;
          }
          // Accept tab-on-tab drops so the tab bar reorders. We
          // figure out left/right insertion side from the cursor's
          // X relative to this tab's midpoint. The pane underneath
          // also accepts drops (split gesture), so we stop
          // propagation here to keep the bar drop self-contained.
          if (!drag.tabId || drag.tabId === t.tabId) return;
          e.preventDefault();
          e.stopPropagation();
          const rect = (e.currentTarget as HTMLElement).getBoundingClientRect();
          const onLeft = e.clientX < rect.left + rect.width / 2;
          tabReorderIndicator = { tabId: t.tabId, side: onLeft ? "left" : "right" };
        }}
        ondragleave={(e: DragEvent) => {
          // Clear the indicator unless the pointer is moving into
          // a descendant element of this tab.
          if (e.relatedTarget && (e.currentTarget as HTMLElement).contains(e.relatedTarget as Node)) {
            return;
          }
          if (tabReorderIndicator?.tabId === t.tabId) tabReorderIndicator = null;
        }}
        ondrop={(e: DragEvent) => {
          if (draggingWs) {
            if (t.workspaceId === draggingWs) return;
            e.preventDefault();
            e.stopPropagation();
            const rect = (e.currentTarget as HTMLElement).getBoundingClientRect();
            moveWsBlock(draggingWs, wsAnchor(t, e.clientX < rect.left + rect.width / 2));
            endWsDrag();
            return;
          }
          if (!drag.tabId || drag.tabId === t.tabId) return;
          e.preventDefault();
          e.stopPropagation();
          const rect = (e.currentTarget as HTMLElement).getBoundingClientRect();
          const onLeft = e.clientX < rect.left + rect.width / 2;
          // Reorder: insert source tab before this one if dropped
          // on the left half, otherwise before the next tab (= after
          // this one).
          if (onLeft) {
            paneTabs.moveTabBefore(drag.tabId, t.tabId);
          } else {
            const idx = paneTabs.tabs.findIndex((tt) => tt.tabId === t.tabId);
            const after = paneTabs.tabs[idx + 1]?.tabId ?? null;
            paneTabs.moveTabBefore(drag.tabId, after);
          }
          adoptFrame(drag.tabId, ws);
          tabReorderIndicator = null;
          drag.end(true);
          draggingTabId = null;
          // A reorder keeps the dragged tab around, so hand focus back to it
          // rather than leaving the user on the tab we borrowed for drop zones.
          if (dragFocusRestore) {
            paneTabs.activateTab(dragFocusRestore);
            dragFocusRestore = null;
          }
        }}
        onauxclick={(e) => {
          // Middle click anywhere on the tab closes it. button === 1
          // is the middle mouse button (left=0, right=2).
          if (e.button === 1) {
            e.preventDefault();
            closeTab(t.tabId);
          }
        }}
        draggable="true"
        ondragstart={(e) => {
          drag.startTab(t.tabId);
          draggingTabId = t.tabId;
          // A tab's own pane refuses its own drop (PaneNode.onDragOver), so
          // dragging the ACTIVE tab used to show no drop zones at all until
          // the user hovered another tab to activate it. Switch focus to the
          // tab that would take over if this one closed, so split zones are
          // live from the first pixel of the drag. Hovering another tab still
          // overrides this (ondragenter below).
          dragFocusRestore = null;
          if (!isDetachedWindow && paneTabs.activeTabId === t.tabId) {
            const fallback = paneTabs.focusFallbackFor(t.tabId);
            if (fallback) {
              dragFocusRestore = t.tabId;
              paneTabs.activateTab(fallback);
            }
          }
          // Replace the OS-default "document with no-drop slash"
          // ghost image with a pill that reads "Detach: <name>".
          // Pairs with effectAllowed='move' so the cursor reads as
          // a copy/move hint instead of a forbidden one.
          const dragN = isDetachedWindow ? 1 : ctxTargets(t.tabId).length;
          setTabDetachDragImage(e.dataTransfer, dragN > 1 ? `${dragN} tabs` : t.title || t.tabId.slice(0, 6));
          // Custom MIME so other apps don't interpret the drag as
          // something they can accept (Chrome would treat text/plain
          // as "open as new tab" and show a green plus over its
          // window; Explorer would offer URL drops, etc.). Our own
          // drop targets don't read this - they pull from the drag
          // store. The benign value is just to keep the drag alive
          // for browsers that hide empty drags.
          try {
            e.dataTransfer?.setData(TAB_DRAG_TYPE, t.tabId);
          } catch { /* ignore */ }
          // Another window takes a tab without a question here, so one with
          // unsaved text is not offered to it.
          const drafts = draftsIn([t]);
          if (drafts.length) {
            // The drag before this one may still be on offer.
            for (const id of [mainDragId, detachedDragId, lastDragId]) if (id) api.windowCancelTabDragStatus(id).catch(console.error);
            mainDragId = detachedDragId = "";
            dragDrafts = drafts;
          } else if (isDetachedWindow) {
            const dragId = `${detachedTabKey}-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 8)}`;
            outstandingDrags.set(dragId, t.tabId);
            detachedDragId = lastDragId = dragId;
            api.windowStartTabDrag(detachedTabKey, tabSessionIds(t.tabId), tabLayoutBlob(t.tabId), dragId).catch(console.error);
          } else if (dragN === 1) {
            // A single tab may be dropped on an open detached window, which
            // claims it (window-level drop there); dragend below only opens
            // a new window when nobody did.
            const dragId = `main-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 8)}`;
            outstandingDrags.set(dragId, t.tabId);
            mainDragId = lastDragId = dragId;
            api.windowStartTabDragFrom("main", t.tabId, tabSessionIds(t.tabId), tabLayoutBlob(t.tabId), dragId).catch(console.error);
          } else {
            mainDragId = "";
          }
          e.stopPropagation();
        }}
        ondragend={(e) => {
          const tabId = draggingTabId;
          const consumed = drag.consumed;
          drag.end();
          draggingTabId = null;
          // Cancelled drag (dropped on nothing, or Esc): put focus back where
          // it was. A consumed drop already handled focus - the pane split
          // removes the source tab, the reorder re-activates it.
          if (dragFocusRestore) {
            if (!consumed && paneTabs.tabs.some((t) => t.tabId === dragFocusRestore)) {
              paneTabs.activateTab(dragFocusRestore);
            }
            dragFocusRestore = null;
          }
          if (dragDrafts.length) {
            if (e.clientX < 0 || e.clientX > window.innerWidth || e.clientY < 0 || e.clientY > window.innerHeight) {
              toast.info(`Unsaved changes in ${dragDrafts.join(", ")}: save them, or move the tab from its menu.`, 6000);
            }
            dragDrafts = [];
            return;
          }
          if (isDetachedWindow) {
            // Cancel the pending drag - no-op if main window already accepted
            // it. Deferred: this dragend and the main window's drop arrive
            // over IPC in no fixed order, and a cancel landing first threw
            // the payload away before the drop could claim it (redock
            // working only some of the time). Keyed by the drag's own id,
            // so a late cancel cannot clear the next drag of this tab. A drag
            // the main window took stays outstanding until tab_drag_accepted.
            const id = detachedDragId;
            setTimeout(() => {
              // Claimed: the tab leaves on tab_drag_accepted. Cleared or
              // replaced by the next drag: nobody will take this one.
              api.windowCancelTabDragStatus(id).then((st) => {
                if (st !== "claimed") outstandingDrags.delete(id);
              }).catch(console.error);
            }, 1500);
          } else {
            const outside = e.clientX < 0 || e.clientX > window.innerWidth ||
                            e.clientY < 0 || e.clientY > window.innerHeight;
            const id = mainDragId;
            mainDragId = "";
            if (!id) {
              if (tabId && outside) void detachTab(tabId, e.screenX, e.screenY);
              return;
            }
            // Released over another of our windows (it may also lie over
            // this one), that window claims the drag; its drop and this
            // dragend arrive in no fixed order, so the cancel waits a moment. Cleared = nobody took it: outside
            // the window that is a new window, as before. Not cleared: the
            // tab leaves here on tab_drag_accepted.
            const sx = e.screenX, sy = e.screenY;
            // The tabs this gesture dragged, before the wait: the
            // selection may change in the meantime.
            const targets = tabId ? ctxTargets(tabId) : [];
            setTimeout(() => {
              // Claimed by another window: the tab leaves on
              // tab_drag_accepted. Cleared, or replaced by the next drag
              // before anyone took it: a drop outside opens a new window.
              api.windowCancelTabDragStatus(id).then((st) => {
                if (st === "claimed") return;
                outstandingDrags.delete(id);
                if (tabId && outside) void detachTab(tabId, sx, sy, targets);
              }).catch(console.error);
            }, 400);
          }
        }}
        oncontextmenu={(e) => openCtxMenu(e, t.tabId)}
      >
        {#if tabReorderIndicator?.tabId === t.tabId}
          <div class="tab-reorder-bar {tabReorderIndicator.side}"></div>
        {/if}
        <button
          class="label"
          onclick={(e) => {
            // Ctrl/Cmd or Shift build a selection for bulk actions and must NOT
            // switch tabs - switching would tear down and rebuild panes under a
            // gesture whose whole point is to stay put. A plain click clears the
            // selection so a later bulk action can't hit tabs the user forgot
            // were selected.
            if (e.ctrlKey || e.metaKey) {
              e.preventDefault();
              tabSelection.toggle(t.tabId);
              return;
            }
            if (e.shiftKey) {
              e.preventDefault();
              tabSelection.range(t.tabId, paneTabs.tabs.map((x) => x.tabId), paneTabs.activeTabId);
              return;
            }
            tabSelection.clear();
            paneTabs.activateTab(t.tabId);
            focusActivePane();
          }}
          title={st.hint}
        >
          <span class="dot" style="background: {st.color}"></span>
          {#each [tabProgress(t.tabId)] as prog (t.tabId)}
            {#if prog}
              <span
                class="prog {prog.state}"
                style:--pct={prog.state === "busy" ? null : `${prog.pct}%`}
                title={progressHint(prog)}
              ></span>
            {:else}
              {@const fin = tabFinished(t.tabId)}
              {#if fin}
                <span
                  class="prog-done"
                  class:error={fin === "error"}
                  title={fin === "error" ? "Finished with an error while you were away" : "Finished while you were away"}
                ></span>
              {/if}
            {/if}
          {/each}
          {#if tabQuickSession(t.tabId)}
            <span class="quick-chip" title="Quick connect - not saved. Right-click to save as a connection.">quick</span>
          {/if}
          {#if t.groupName}
            <span
              class="group-chip"
              style:background={t.groupColor ?? "var(--surface1)"}
              style:color={t.groupColor === "var(--yellow)" ? "var(--on-yellow)" : undefined}
              title="Group: {t.groupName}"
            >{t.groupName}</span>
          {/if}
          {#if tabKafkaListen(t.tabId)}
            {@const kl = tabKafkaListen(t.tabId)}
            {#if kl}
              <span class="kafka-listen" class:bad={kl.failed > 0} title={kl.tip}>{kl.failed > 0 ? "!" : ""}{kl.running + kl.failed}</span>
            {/if}
          {/if}
          {#if tabRecordingCount(t.tabId) > 0}
            <span
              class="rec-dot"
              title={tabRecordingCount(t.tabId) === 1
                ? "Recording session"
                : `Recording ${tabRecordingCount(t.tabId)} panes`}
            ></span>
          {/if}
          {#if tabHasSharedSession(t.tabId)}
            {@const lvl = tabGrantLevel(t.tabId)}
            <span
              class="mcp-badge"
              class:lvl-run={lvl === "read-run"}
              class:lvl-yolo={lvl === "read-run-yolo"}
              title={mcpLevelTitle(lvl)}
            >
              <IconBot size={10} />
            </span>
          {/if}
          {#if tabHasGuest(t.tabId)}
            <span
              class="share-badge"
              class:control={tabHasControlGuest(t.tabId)}
              title={tabHasControlGuest(t.tabId)
                ? "A browser guest can type in this session"
                : "Shared to a browser guest (read-only)"}
            >●</span>
          {/if}
          {#if shareShared.isGuestViewing(t.tabId)}
            <span class="guest-watching" title="Your guest is looking at this tab"></span>
          {/if}
          {#if tabBroadcastState(t.tabId) !== "none"}
            {@const groups = tabBroadcastGroups(t.tabId)}
            <span
              class="bcast"
              class:partial={tabBroadcastState(t.tabId) === "partial"}
              title={(tabBroadcastState(t.tabId) === "all" ? "All panes broadcast" : "Some panes broadcast") + (groups.length > 0 ? " - groups: " + groups.join(", ") : "")}
            >
              <IconBroadcast size={10} />
              {#if groups.length > 1}<span class="bcast-groups">{groups.join(",")}</span>{/if}
            </span>
          {/if}
          {#each [tabIconFor(t.tabId)] as tabIcon (t.tabId)}
            {#if tabIcon && (tabIcon.imageId || tabIcon.name)}
              <span class="tab-icon">
                <Icon imageId={tabIcon.imageId} iconName={tabIcon.name} iconColor={tabIcon.color} size={13}>
                  <IconHost size={13} />
                </Icon>
              </span>
            {/if}
          {/each}
          <span class="tab-label-segs">
            {#if t.titleCustom && t.title}
              {t.title}
            {:else if segs.length === 0}
              {tabTitle(t.tabId)}
            {:else if segs.length <= 3}
              {#each segs as seg, i (i)}
                {#if i > 0}<span class="seg-sep">|</span>{/if}
                {seg.name}
                {#if seg.kind === "sftp"}<IconFolder size={11} class="sftp-marker" />{/if}
              {/each}
            {:else}
              {#each segs.slice(0, 2) as seg, i (i)}
                {#if i > 0}<span class="seg-sep">|</span>{/if}
                {seg.name}
                {#if seg.kind === "sftp"}<IconFolder size={11} class="sftp-marker" />{/if}
              {/each}
              <span class="seg-more">+{segs.length - 2}</span>
            {/if}
          </span>
          {#if appPrefs.tabTimer}
            {@const up = tabUptimeLabel(t.tabId)}
            {#if up}<span class="uptime" title="Connected for {up}">{up}</span>{/if}
          {/if}
        </button>
        <button class="close" onclick={() => closeTab(t.tabId)} title="Close tab">✕</button>
      </div>
    {/each}
    {#if newTabActions.available}
      <button
        class="newtab"
        title="New tab (Ctrl+click for {newTabActions.localShellLabel})"
        aria-label="New tab"
        onclick={openNewTabMenu}
        onauxclick={(e) => { if (e.button === 1) openNewTabMenu(e); }}
      >+</button>
    {/if}
    <div class="tabbar-end">
      <button
        class="bcast-btn"
        class:active={broadcast.totalMembers() > 1}
        title={broadcast.totalMembers() > 1
          ? `Broadcast active: ${broadcast.totalMembers()} sessions across all groups`
          : "Broadcast manager"}
        onclick={() => (broadcastManagerOpen = true)}
      >
        <IconBroadcast size={13} />
        {#if broadcast.totalMembers() > 1}<span class="bcount">{broadcast.totalMembers()}</span>{/if}
      </button>
    </div>
  </div>
  {#if newTabMenu}
    <div class="ctx-backdrop" role="presentation" onclick={closeNewTabMenu}
         oncontextmenu={(e) => { e.preventDefault(); closeNewTabMenu(); }}></div>
    <div
      class="ctx-menu"
      bind:this={newTabMenuEl}
      use:dismiss={{ onDismiss: closeNewTabMenu }}
      style="left: {newTabMenu.x}px; top: {newTabMenu.y}px"
      role="menu"
      tabindex="-1"
    >
      <button
        role="menuitem"
        onclick={() => { closeNewTabMenu(); newTabActions.openPalette?.(); }}
      >
        Connect to...
        <span class="ctx-key">Ctrl+K</span>
      </button>
      <button
        role="menuitem"
        onclick={() => { closeNewTabMenu(); quickConnect.show(); }}
      >
        Quick connect...
      </button>
      <button
        role="menuitem"
        onclick={() => { closeNewTabMenu(); newTabActions.openLocalShell?.(); }}
      >
        New {newTabActions.localShellLabel}
      </button>
    </div>
  {/if}
  {#if wsMenu}
    {@const w = workspaces.byId(wsMenu.id)}
    <div class="ctx-backdrop" role="presentation" onclick={() => (wsMenu = null)} oncontextmenu={(e) => { e.preventDefault(); wsMenu = null; }}></div>
    <div class="ctx-menu" use:dismiss={{ onDismiss: () => (wsMenu = null) }} style="left: {wsMenu.x}px; top: {wsMenu.y}px;">
      <div class="ctx-heading">Workspace {w?.name}</div>
      <button onclick={() => wsSave(wsMenu!.id)}>
        <IconSave size={13} /> Save changes
      </button>
      <button onclick={() => wsClose(wsMenu!.id)}>
        <IconX size={13} /> Close workspace ({workspaces.tabsOf(wsMenu.id).length} tabs)
      </button>
      <div class="ctx-sep"></div>
      <button onclick={() => { workspaces.setCompactLabels(!workspaces.compactLabels); wsMenu = null; }}>
        <IconWorkspace size={13} /> {workspaces.compactLabels ? "Show workspace names" : "Compact labels (icon only)"}
      </button>
    </div>
  {/if}
  {#if ctxMenu}
    <div class="ctx-backdrop" role="presentation" onclick={closeCtxMenu} oncontextmenu={(e) => { e.preventDefault(); closeCtxMenu(); }}></div>
    <div class="ctx-menu" bind:this={ctxMenuEl} use:dismiss={{ onDismiss: closeCtxMenu }} style="left: {ctxMenu.x}px; top: {ctxMenu.y}px;">
      {#if ctxTargets(ctxMenu.tabId).length > 1}
        {@const bulkN = ctxTargets(ctxMenu.tabId).length}
        <div class="ctx-heading">All {bulkN} selected tabs</div>
        <button onclick={() => { bulkAddToBroadcast(ctxMenu!.tabId); closeCtxMenu(); }}>
          <IconBroadcast size={13} /> Add {bulkN} tabs to broadcast
        </button>
        <button onclick={() => { bulkRemoveFromBroadcast(ctxMenu!.tabId); closeCtxMenu(); }}>
          <IconBroadcast size={13} /> Remove {bulkN} tabs from broadcast
        </button>
        {#if mcpBridge.enabled}
          <button onclick={() => { bulkShareLlm(ctxMenu!.tabId, "read"); closeCtxMenu(); }}>
            <IconBot size={13} /> Share {bulkN} with LLM - read only
          </button>
          <button onclick={() => { bulkShareLlm(ctxMenu!.tabId, "read-run"); closeCtxMenu(); }}>
            <IconBot size={13} /> Share {bulkN} with LLM - read + run
          </button>
          <button class="yolo" onclick={() => { bulkShareLlm(ctxMenu!.tabId, "read-run-yolo"); closeCtxMenu(); }}>
            <IconBot size={13} /> Share {bulkN} with LLM - auto-run (YOLO)
          </button>
        {/if}
        <button onclick={() => { const id = ctxMenu!.tabId; closeCtxMenu(); bulkTransfer(id, "upload"); }}>
          <IconUpload size={13} /> Upload file to {bulkN} tabs…
        </button>
        <button onclick={() => { const id = ctxMenu!.tabId; closeCtxMenu(); bulkTransfer(id, "download"); }}>
          <IconDownload size={13} /> Download files from {bulkN} tabs…
        </button>
        <button onclick={() => { const id = ctxMenu!.tabId; closeCtxMenu(); bulkReconnect(id); }}>
          <IconRefresh size={13} /> Reconnect {bulkN} tabs
        </button>
        <button onclick={() => { bulkHideTabs(ctxMenu!.tabId); closeCtxMenu(); }}>
          <IconEyeOff size={13} /> Hide {bulkN} tabs (keep running)
        </button>
        <button onclick={() => { const id = ctxMenu!.tabId; closeCtxMenu(); newWorkspaceFromTabs(id); }}>
          <IconWorkspace size={13} /> New workspace from {bulkN} tabs…
        </button>
        <button onclick={() => { bulkMergeIntoGrid(ctxMenu!.tabId); closeCtxMenu(); }}>
          <IconSplitV size={13} /> Merge {bulkN} tabs into a grid
        </button>
        <button class="danger" onclick={() => { bulkCloseTabs(ctxMenu!.tabId); closeCtxMenu(); }}>
          <IconX size={13} /> Close {bulkN} tabs
        </button>
        <div class="ctx-sep"></div>
      {/if}
      {#if ctxTargets(ctxMenu.tabId).length > 1}
        <!-- Everything below acts on the right-clicked tab ALONE, not the
             selection. Without a heading the menu shows "Close 7 tabs" and
             "Close tab" with nothing saying which is which. -->
        <div class="ctx-heading">Just "{tabLabel(ctxMenu.tabId)}"</div>
      {/if}
      <button onclick={() => { duplicateTab(ctxMenu!.tabId); closeCtxMenu(); }}>
        <IconCopy size={13} /> Duplicate tab
      </button>
      {#if tabDbConnId(ctxMenu.tabId)}
        <button onclick={() => { connectionActions.openDb(tabDbConnId(ctxMenu!.tabId)!); closeCtxMenu(); }}>
          <IconDb size={13} /> Open database
        </button>
      {/if}
      {#if tabKafkaConnId(ctxMenu.tabId)}
        <button onclick={() => { connectionActions.openKafka(tabKafkaConnId(ctxMenu!.tabId)!); closeCtxMenu(); }}>
          <IconKafka size={13} /> Open Kafka
        </button>
      {/if}
      {#if tabVncConnId(ctxMenu.tabId)}
        <button onclick={() => { connectionActions.openVncConnection(tabVncConnId(ctxMenu!.tabId)!); closeCtxMenu(); }}>
          Open VNC console
        </button>
      {:else if tabProxmoxConsole(ctxMenu.tabId)}
        {@const pc = tabProxmoxConsole(ctxMenu.tabId)!}
        <button onclick={() => { connectionActions.openVncProxmox(pc.folderId, pc.entryId); closeCtxMenu(); }}>
          Open VNC console
        </button>
      {/if}
      {#if tabQuickSession(ctxMenu.tabId)}
        <button onclick={() => { quickConnect.saveAsConnection(tabQuickSession(ctxMenu!.tabId)!); closeCtxMenu(); }}>
          <IconSave size={13} /> Save as connection…
        </button>
      {/if}
      <button onclick={() => { renameTab(ctxMenu!.tabId); closeCtxMenu(); }}>
        <IconPencil size={13} /> Rename tab…
      </button>
      <button onclick={() => { setTabGroupName(ctxMenu!.tabId); closeCtxMenu(); }}>
        <IconWorkspace size={13} /> Set group name…
      </button>
      <button onclick={() => { paneTabs.setHidden(ctxMenu!.tabId, true); closeCtxMenu(); }}>
        <IconEyeOff size={13} /> Hide tab (keeps running)
      </button>
      {#each workspaces.list.filter((w) => w.id !== tabFrame(ctxMenu!.tabId) && workspaces.isOpen(w.id)) as w (w.id)}
        <button onclick={() => { moveIntoFrame(ctxTargets(ctxMenu!.tabId), w.id); closeCtxMenu(); }}>
          <IconWorkspace size={13} /> Add to workspace "{w.name}"
        </button>
      {/each}
      {#if tabFrame(ctxMenu.tabId)}
        <button onclick={() => { moveIntoFrame(ctxTargets(ctxMenu!.tabId), undefined); closeCtxMenu(); }}>
          <IconWorkspace size={13} /> Remove from workspace "{workspaces.byId(tabFrame(ctxMenu.tabId))?.name}"
        </button>
      {/if}
      {#if ctxTargets(ctxMenu.tabId).length === 1}
        <button onclick={() => { const id = ctxMenu!.tabId; closeCtxMenu(); newWorkspaceFromTabs(id); }}>
          <IconWorkspace size={13} /> New workspace from this tab…
        </button>
      {/if}
      {#if currentGroup(ctxMenu.tabId)}
        <button onclick={() => { paneTabs.setGroup(ctxMenu!.tabId, undefined, undefined); closeCtxMenu(); }}>
          Clear group
        </button>
      {/if}
      <div class="ctx-sep"></div>
      <button onclick={() => { detachTab(ctxMenu!.tabId); closeCtxMenu(); }}>
        <IconPopOut size={13} /> {ctxTargets(ctxMenu.tabId).length > 1 ? `Detach ${ctxTargets(ctxMenu.tabId).length} tabs to a new window` : "Detach to new window"}
      </button>
      {#if shareBridge.enabled}
        <button onclick={() => { openShareDialog(ctxMenu!.tabId); closeCtxMenu(); }}>
          <IconGlobe size={13} />
          Share to browser…
        </button>
        {#each sharesWithoutTab(ctxMenu.tabId) as sh (sh.shareId)}
          <button onclick={() => { addTabToShare(ctxMenu!.tabId, sh.shareId); closeCtxMenu(); }}>
            Add to share ({sh.label})
          </button>
        {/each}
      {/if}
      {#each sendTargets as w (w.name)}
        <button onclick={() => { sendTabToWindow(ctxMenu!.tabId, w.name); closeCtxMenu(); }}>
          <IconExternalLink size={13} /> Send to {w.label}
        </button>
      {/each}
      {#if tabActiveSessionId(ctxMenu.tabId)}
        {@const recSid = tabActiveSessionId(ctxMenu.tabId)!}
        {#if recording.isRecording(recSid)}
          <button onclick={() => { recording.stop(recSid); closeCtxMenu(); }}>
            <IconStop size={13} />
            Stop recording
          </button>
        {:else}
          <button onclick={() => { recording.start(recSid); closeCtxMenu(); }}>
            <IconPlay size={13} />
            Record session
          </button>
        {/if}
      {/if}
      {#if tabBroadcastState(ctxMenu.tabId) === "all"}
        <button onclick={() => { tabRemoveAllFromBroadcast(ctxMenu!.tabId); closeCtxMenu(); }}>
          <IconBroadcast size={13} /> Remove from broadcast
        </button>
      {:else if tabBroadcastState(ctxMenu.tabId) === "partial"}
        <button onclick={() => { tabAddAllToBroadcast(ctxMenu!.tabId); closeCtxMenu(); }}>
          <IconBroadcast size={13} /> Add remaining panes to broadcast
        </button>
      {:else}
        <button onclick={() => { tabAddAllToBroadcast(ctxMenu!.tabId); closeCtxMenu(); }}>
          <IconBroadcast size={13} /> Add to broadcast
        </button>
      {/if}
      {#if tabIsGrouped(ctxMenu.tabId)}
        <button onclick={() => { paneTabs.ungroupTab(ctxMenu!.tabId); closeCtxMenu(); }}>
          <IconSplitH size={13} /> Split panes into separate tabs
        </button>
      {/if}
      <div class="ctx-sep"></div>
      <button class="danger" onclick={() => { closeTab(ctxMenu!.tabId); closeCtxMenu(); }}>
        <IconX size={13} /> Close tab
      </button>
      {#if visTabs.length > 1}
        <button class="danger" onclick={() => { const id = ctxMenu!.tabId; closeCtxMenu(); void closeAllTabs(id); }}>
          <IconX size={13} /> Close other tabs
        </button>
        <button class="danger" onclick={() => { closeCtxMenu(); void closeAllTabs(); }}>
          <IconX size={13} /> Close all tabs
        </button>
      {/if}
    </div>
  {/if}

  <!-- Always in the DOM (grid needs a stable child count); collapses to 0
       height when there's no control guest. -->
  <div class="control-guest-banner" class:shown={activeTabHasControlGuest}>
    <span>A browser guest can type in this terminal.</span>
    <button onclick={stopAllShares}>End sharing</button>
  </div>
  <div class="term-area">
    {#each paneTabs.tabs as t (t.tabId)}
      <div class="tab-content" class:active={paneTabs.activeTabId === t.tabId}>
        <PaneNode tabId={t.tabId} node={t.root} />
      </div>
    {/each}
  </div>
</div>

{#if gridPickerIds}
  <GridPicker
    count={gridPickerIds.length}
    onPick={(c, r) => applyGridMerge(c, r)}
    onCancel={() => (gridPickerIds = null)}
  />
{/if}

<!-- tcpdump capture overlays live HERE, above the pane tree, mounted once
     per session and keyed by sessionId. This is what makes a capture
     survive every layout mutation (split, SFTP-split, closing one side
     of a split, drag, redock) - none of which touch this list, because
     the key is the stable sessionId, not a pane/leaf id that layout ops
     rewrite. Only sessions that belong to THIS window appear (a detached
     session resolves to no tab here, so its capture is owned by its own
     window). The overlay is hidden when minimised or when its session
     isn't on the active tab, so you never see another tab's capture. -->
{#each tcpdump.list() as cap (cap.sessionId)}
  {#if paneTabs.findTabForSession(cap.sessionId) && tcpdump.modeOf(cap.sessionId) !== "detached"}
    <TcpdumpModal
      sessionId={cap.sessionId}
      hidden={tcpdump.modeOf(cap.sessionId) === "minimized" || !tcpdumpOnActiveTab(cap.sessionId)}
      onClose={() => tcpdump.close(cap.sessionId)}
      onMinimize={() => tcpdump.minimize(cap.sessionId)}
      onStats={(s) => tcpdump.setStats(cap.sessionId, s)}
    />
  {/if}
{/each}

{#each logtail.list() as lt (lt.sessionId)}
  {#if paneTabs.findTabForSession(lt.sessionId) && logtail.modeOf(lt.sessionId) !== "detached"}
    <LogTailModal
      sessionId={lt.sessionId}
      hidden={logtail.modeOf(lt.sessionId) === "minimized" || !tcpdumpOnActiveTab(lt.sessionId)}
      onClose={() => logtail.close(lt.sessionId)}
      onMinimize={() => logtail.minimize(lt.sessionId)}
      onStats={(s) => logtail.setStats(lt.sessionId, s)}
      onDetach={() => detachLogtail(lt.sessionId)}
    />
  {/if}
{/each}


<BroadcastManager open={broadcastManagerOpen} onClose={() => (broadcastManagerOpen = false)} />
{#if shareDialogOpen}
  <ShareDialog onClose={() => (shareDialogOpen = false)} />
{/if}


<style>
  .area {
    display: grid;
    /* Tab row grows to fit however many wrapped rows it needs; the optional
       control-guest banner takes its own auto row; the terminal pane takes the
       rest. The banner row collapses to 0 when absent (no banner element), so
       this is safe with or without it. Previously grid-template-rows was
       `auto 1fr` with only two rows - adding the banner as a third child pushed
       the terminal into an implicit 0-height row, so the red banner filled the
       screen and the terminal vanished. */
    grid-template-rows: auto auto 1fr;
    height: 100%;
    background: var(--mantle);
    overflow: hidden;
  }
  .tabbar {
    /* Wrap rows instead of scrolling horizontally - at smaller widths
       or with many long-named connections, a single-row scroll bar
       hides tabs the user needs to click. flex-wrap keeps everything
       visible without scroll. Each tab gets a max-width + ellipsis so
       one screaming-long hostname can't push the others off-row.
       No max-height: the bar grows to fit every tab so nothing is
       hidden behind a vertical scrollbar. The terminal pane below
       shrinks to compensate. */
    display: flex;
    flex-wrap: wrap;
    align-items: stretch;
    background: var(--crust);
    border-bottom: 1px solid var(--surface0);
  }
  .ctx-backdrop {
    position: fixed;
    inset: 0;
    z-index: 100;
  }
  .ctx-menu {
    position: fixed;
    z-index: 101;
    background: var(--base);
    border: 1px solid var(--surface0);
    border-radius: var(--r-md);
    padding: 0.25rem;
    min-width: 140px;
    box-shadow: 0 4px 16px rgba(0,0,0,0.5);
    /* With a selection the menu carries two full sections and can outgrow a
       short window, so it scrolls rather than spilling past the edge. */
    max-height: calc(100vh - 16px);
    overflow-y: auto;
  }
  /* Icons sit in a fixed-width slot so labels line up whether or not an entry
     has one, and are muted so they read as a hint rather than competing with
     the text. */
  .ctx-menu button :global(svg) {
    width: 13px;
    flex: none;
    color: var(--subtext0);
  }
  .ctx-menu button.danger { color: var(--red-text); }
  .ctx-menu button.danger :global(svg) { color: var(--red); }
  .ctx-menu button {
    display: flex;
    align-items: center;
    gap: 0.45rem;
    display: block;
    width: 100%;
    background: transparent;
    border: none;
    color: var(--text);
    padding: 0.35rem 0.75rem;
    text-align: left;
    font: inherit;
    font-size: var(--fs-sm);
    cursor: pointer;
    border-radius: var(--r-sm);
  }
  .ctx-menu button:hover { background: var(--surface0); }

  .tab-reorder-bar {
    position: absolute;
    top: 0;
    bottom: 0;
    width: 2px;
    background: var(--blue);
    pointer-events: none;
    z-index: 5;
  }
  .tab-reorder-bar.left  { left: -1px; }
  .tab-reorder-bar.right { right: -1px; }

  .tab {
    display: flex;
    align-items: center;
    background: var(--crust);
    border-right: 1px solid var(--surface0);
    border-bottom: 1px solid var(--surface0);
    color: var(--subtext0);
    font-size: var(--fs-sm);
    min-width: 0;
    /* Cap a single tab's width - long hostnames truncate with
       ellipsis below in .label. Without this the first big tab
       eats the row and forces wrapping after just one entry. */
    max-width: 220px;
    cursor: grab;
    position: relative;
  }
  .tab.tagged::before {
    content: "";
    position: absolute;
    left: 0; right: 0;
    top: 0;
    height: 2px;
    background: var(--tag-color);
  }
  /* Workspace frame: a border drawn over the run of tabs, closed by the
     label on the left and the last tab on the right. An overlay rather than
     real borders so the tab sizes do not shift when a frame appears. */
  .tab.ws-in::after {
    content: "";
    position: absolute;
    /* Over the tab's own 1px bottom/right borders, so the frame lines up
       with the label's border instead of sitting 1px higher. */
    inset: 0 -1px -1px 0;
    border-top: 2px solid var(--ws-color);
    border-bottom: 2px solid var(--ws-color);
    pointer-events: none;
  }
  .tab.ws-end::after {
    border-right: 2px solid var(--ws-color);
    border-radius: 0 5px 5px 0;
  }
  .ws-frame-label {
    display: flex;
    align-items: center;
    gap: 4px;
    padding: 0 7px;
    border: 2px solid var(--ws-color);
    border-right: none;
    border-radius: 5px 0 0 5px;
    background: color-mix(in srgb, var(--ws-color) 18%, var(--crust));
    color: var(--ws-color);
    font-size: var(--fs-xs);
    font-weight: 600;
    max-width: 160px;
    cursor: pointer;
  }
  .ws-frame-label span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .quick-chip {
    font-size: var(--fs-xs);
    font-weight: 600;
    text-transform: uppercase;
    letter-spacing: 0.03em;
    color: var(--peach-text);
    border: 1px solid color-mix(in srgb, var(--peach) 55%, transparent);
    border-radius: var(--r-sm);
    padding: 0 3px;
    margin-right: 3px;
    flex: none;
  }
  .ws-frame-label.compact { padding: 0 5px; }
  .ws-frame-label { position: relative; cursor: grab; }
  .ws-frame-label.dragging { opacity: 0.5; }
  .ws-edge-bar { position: absolute; left: -3px; top: 0; bottom: 0; width: 2px; background: var(--blue); pointer-events: none; }
  .ws-frame-label.drop-hover { background: color-mix(in srgb, var(--ws-color) 45%, var(--crust)); }
  .ws-dirty {
    width: 6px; height: 6px; border-radius: 50%;
    background: var(--ws-color);
    flex: none;
  }
  .ws-frame-label:hover { background: color-mix(in srgb, var(--ws-color) 30%, var(--crust)); }
  .tab.active {
    background: var(--mantle);
    color: var(--text);
    /* Visible underline so the active tab is findable when the bar
       wraps to multiple rows. Color matches the nav-tab indicator
       in App.svelte for consistency. */
    box-shadow: inset 0 -2px 0 var(--blue);
  }
  .tab.closed .label {
    color: var(--overlay0);
    font-style: italic;
  }
  .label {
    background: transparent;
    border: 0;
    color: inherit;
    padding: 0.4rem 0.6rem;
    cursor: pointer;
    display: flex;
    align-items: center;
    gap: 0.4rem;
    font: inherit;
    min-width: 0;
    /* Truncate long names so the .tab cap above actually clips
       cleanly; flex children need the explicit overflow chain. */
    overflow: hidden;
    white-space: nowrap;
    text-overflow: ellipsis;
  }
  .label > :not(.dot):not(.bcast) {
    /* The actual title text - wrap it in the flex layout and let
       it ellipsis. The dot + broadcast badge stay fixed-size. */
    overflow: hidden;
    white-space: nowrap;
    text-overflow: ellipsis;
  }
  .tab-icon {
    display: inline-flex;
    align-items: center;
    flex-shrink: 0;
    margin-right: 0.25rem;
  }
  .tab-label-segs {
    display: inline-flex;
    align-items: center;
    gap: 0.25rem;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .seg-sep { color: var(--surface1); padding: 0 0.05rem; }
  .seg-more { color: var(--overlay1); font-size: var(--fs-xs); margin-left: 0.15rem; }
  /* Yellow tint for SFTP folder marker - matches the openSftp pane
     toolbar button colour. */
  :global(.tab-label-segs .sftp-marker) { color: var(--yellow-text); }
  .uptime {
    color: var(--overlay0);
    font-size: var(--fs-xs);
    margin-left: 0.3rem;
    font-variant-numeric: tabular-nums;
  }
  .group-chip {
    color: var(--on-accent);
    font-size: var(--fs-xs);
    font-weight: 600;
    padding: 0 0.35rem;
    border-radius: 999px;
    line-height: 1.4;
    margin-right: 0.25rem;
    max-width: 7rem;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .close {
    background: transparent;
    border: 0;
    color: var(--overlay0);
    cursor: pointer;
    padding: 0.4rem 0.5rem;
    font: inherit;
  }
  .close:hover { color: var(--red-text); }
  .dot {
    width: 7px; height: 7px;
    border-radius: 50%;
    display: inline-block;
  }
  /* OSC 9;4 progress. A ring: spinning arc while busy, filled by --pct
     for a percentage, yellow when paused, red on an error. */
  .prog {
    box-sizing: border-box;
    width: 11px; height: 11px;
    border-radius: 50%;
    flex-shrink: 0;
    margin-right: 0.15rem;
    --ring: var(--blue);
    /* The track is tinted with the state colour, so a pause or an error at
       0% still reads yellow or red. */
    background: conic-gradient(var(--ring) var(--pct, 0%), color-mix(in srgb, var(--ring) 30%, var(--surface1)) 0);
    /* Punch the middle out so the ring sits on any tab background. */
    mask: radial-gradient(circle, transparent 2.5px, #000 3px);
  }
  .prog.paused { --ring: var(--yellow); }
  .prog.error { --ring: var(--red); }
  .prog.busy {
    background: none;
    mask: none;
    border: 2px solid var(--surface1);
    border-top-color: var(--blue);
    /* Same outer size as the ring: border-box counts the border in. */
    box-sizing: border-box;
    width: 11px; height: 11px;
    animation: prog-spin 0.9s linear infinite;
  }
  @keyframes prog-spin { to { transform: rotate(360deg); } }
  @media (prefers-reduced-motion: reduce) {
    .prog.busy { animation: none; border-color: var(--blue); }
  }
  /* A run finished in a tab you were not looking at. Cleared on view. */
  .prog-done {
    width: 8px; height: 8px;
    border-radius: 50%;
    flex-shrink: 0;
    margin-right: 0.15rem;
    background: var(--blue);
    box-shadow: 0 0 0 2px color-mix(in srgb, var(--blue) 30%, transparent);
  }
  .prog-done.error {
    background: var(--red);
    box-shadow: 0 0 0 2px color-mix(in srgb, var(--red) 30%, transparent);
  }
  .rec-dot {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    background: var(--red);
    margin-right: 0.15rem;
    flex-shrink: 0;
    animation: rec-pulse 1.6s ease-in-out infinite;
  }
  @keyframes rec-pulse {
    0%, 100% { opacity: 1; }
    50% { opacity: 0.35; }
  }
  /* Colour encodes the grant level (see PaneNode's .llm-share): blue =
     read-only, yellow = read + run, red = auto-run/YOLO. A tab shows the
     riskiest level among its panes. */
  /* The bulk YOLO entry grants auto-run across several sessions at once, so
     it must not look like the two share entries above it. Same red accent the
     share popover uses for the same grant. */
  .ctx-menu button.yolo { color: var(--red-text); }
  .ctx-heading {
    padding: 0.25rem 0.6rem;
    font-size: var(--fs-xs);
    color: var(--subtext0);
  }
  .ctx-sep {
    height: 1px;
    background: var(--surface1);
    margin: 0.25rem 0;
  }
  /* Multi-selection marker. Must read differently from .active - the active
     tab is the one on screen, a selected tab is one a bulk action will hit,
     and a tab can be both at once. */
  .tab.multi-selected {
    outline: 1px solid var(--blue);
    outline-offset: -1px;
    background: color-mix(in srgb, var(--blue) 14%, transparent);
  }
  .hidden-chip {
    display: inline-flex;
    align-items: center;
    gap: 0.2rem;
    flex: none;
    margin-right: 0.2rem;
    padding: 0.1rem 0.35rem;
    background: var(--surface0);
    border: 1px solid var(--surface1);
    border-radius: var(--r-sm);
    color: var(--subtext0);
    font-size: var(--fs-xs);
    cursor: pointer;
  }
  .hidden-chip:hover { color: var(--text); border-color: var(--overlay0); }
  .mcp-badge {
    display: inline-flex;
    align-items: center;
    color: var(--blue-text);
    margin-right: 0.15rem;
    flex-shrink: 0;
  }
  .mcp-badge.lvl-run { color: var(--yellow-text); }
  .mcp-badge.lvl-yolo { color: var(--red-text); }
  .share-badge {
    display: inline-flex;
    align-items: center;
    color: var(--green-text);
    font-size: var(--fs-xs);
    margin-right: 0.15rem;
    flex-shrink: 0;
  }
  /* The banner stays a grid child even when inactive - display:none would
     remove it from the grid, shifting .term-area into the middle `auto` row
     (0 height) instead of the `1fr` row, which blanked the terminal. So it
     collapses via height/padding/border, keeping the row count stable. */
  .control-guest-banner {
    display: flex;
    align-items: center;
    justify-content: center;
    gap: 0.8rem;
    background: var(--red);
    color: var(--base);
    font-size: var(--fs-sm);
    font-weight: 600;
    height: 0;
    padding: 0;
    overflow: hidden;
    visibility: hidden;
  }
  .control-guest-banner.shown {
    height: auto;
    padding: 0.3rem 0.6rem;
    visibility: visible;
  }
  .control-guest-banner button {
    background: var(--base);
    color: var(--red-text);
    border: none;
    border-radius: var(--r-md);
    padding: 0.15rem 0.7rem;
    cursor: pointer;
    font-weight: 600;
  }
  .share-badge.control {
    color: var(--red-text);
    animation: rec-pulse 1.6s ease-in-out infinite;
  }
  /* A small ring marking the tab a guest is currently looking at. Distinct
     from the filled share dot (a guest is attached) - this is a hollow ring
     (a guest's gaze). No emoji, per house style. */
  .guest-watching {
    display: inline-block;
    width: 7px;
    height: 7px;
    border: 1.5px solid var(--sky, #89dceb);
    border-radius: 50%;
    margin-right: 0.2rem;
    flex-shrink: 0;
  }
  .bcast {
    display: inline-flex;
    align-items: center;
    gap: 0.2rem;
    color: var(--peach-text);
    margin-right: 0.15rem;
  }
  .bcast.partial { opacity: 0.55; }
  .bcast-groups {
    font-size: var(--fs-xs);
    line-height: 1;
    color: var(--tint-text, var(--peach-text));
    background: color-mix(in oklab, var(--peach) 18%, transparent);
    padding: 0.05rem 0.25rem;
    border-radius: var(--r-md);
    max-width: 8ch;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  /* Sits in the flex flow right after the last tab, so it travels with
     them and wraps onto the next row with them - the strip wraps rather
     than scrolling (see .tabbar), so there is no edge to pin it to and
     pinning it right would read as a toolbar button instead of "new tab".
     Deliberately narrower than a tab and without the tab's border-right,
     so it reads as an affordance rather than an empty tab. */
  .newtab {
    background: transparent;
    border: 0;
    border-bottom: 1px solid var(--surface0);
    color: var(--subtext0);
    font-size: var(--fs-md);
    line-height: 1;
    padding: 0 0.6rem;
    cursor: pointer;
    align-self: stretch;
  }
  .newtab:hover {
    background: var(--surface0);
    color: var(--text);
  }
  /* Shortcut hint, right-aligned within the entry. The menu teaches the
     keyboard route so the button becomes unnecessary over time.
     .ctx-menu button resolves to display:block (it declares flex and then
     block, and the later wins), so this floats rather than relying on
     margin-left:auto, which would need a flex parent. Left alone
     deliberately - changing that display would reflow every existing
     entry in this menu. */
  .ctx-key {
    float: right;
    padding-left: 1.5rem;
    color: var(--overlay0);
    font-size: var(--fs-xs);
  }
  .tabbar-end {
    margin-left: auto;
    display: flex;
    align-items: center;
    padding: 0 0.3rem;
    border-left: 1px solid var(--surface0);
  }
  .bcast-btn {
    background: transparent; color: var(--subtext0); border: 0;
    padding: 0.3rem 0.45rem;
    cursor: pointer; border-radius: var(--r-sm);
    display: inline-flex; align-items: center; gap: 0.25rem;
  }
  .bcast-btn:hover { background: var(--surface0); color: var(--text); }
  .bcast-btn.active {
    background: var(--peach);
    color: var(--on-accent);
  }
  .bcast-btn.active:hover { background: #f9c89a; }
  .bcount { font-size: var(--fs-xs); font-weight: 600; }
  .term-area {
    position: relative;
    overflow: hidden;
  }
  .tab-content {
    position: absolute;
    inset: 0;
    visibility: hidden;
    pointer-events: none;
  }
  .tab-content.active {
    visibility: visible;
    pointer-events: auto;
  }
  .kafka-listen { flex: none; min-width: 1.1em; padding: 0 0.3em; font-size: var(--fs-xs); line-height: 1.4; text-align: center; border-radius: var(--r-md); background: color-mix(in srgb, var(--green) 28%, transparent); color: var(--tint-text, var(--green-text)); }
  .kafka-listen.bad { background: color-mix(in srgb, var(--red) 28%, transparent); color: var(--tint-text, var(--red-text)); }
</style>
