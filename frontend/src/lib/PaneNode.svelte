<script lang="ts">
  // Recursive component: renders either one Terminal (leaf) or two PaneNodes
  // with a resize handle between them (split).

  import { askOpen } from "./askOpen";
  import Terminal from "./Terminal.svelte";
  import SftpPane from "./SftpPane.svelte";
  import VncPane from "./VncPane.svelte";
  import PaneNodeSelf from "./PaneNode.svelte";
  import { paneTabs, sessions, drag, tree, view, mcpShared, mcpBridge, type PaneNode } from "./stores.svelte";
  import { showConfirm } from "./confirmModal.svelte.ts";
  import { fleet, TLS_WARN_DAYS } from "./fleetStore.svelte";
  import { reopenLike } from "./treeSessions.svelte";
  import { api, dbEngineInfo, type ServerStats } from "./api";
  import ServerStatusModal from "./ServerStatusModal.svelte";
  import { connectionCheck } from "./connectionCheck.svelte";
  import { copyText, copySensitive } from "./clipboard";
  import {
    IconHost, IconUser, IconLock, IconClipboardCopy, IconFolder,
    IconRotateCw, IconSplitH, IconSplitV, IconX, IconBroadcast, IconPopOut,
    IconActivity, IconGlobe, IconTunnel, IconSearch, IconSettings, IconVpn,
    IconBot, IconFile, IconCopy, IconChevronDown, IconWrench, IconShieldCheck, IconDisk,
  } from "./iconMap";
  import { broadcast } from "./broadcast.svelte";
  import { tcpdump } from "./tcpdumpStore.svelte";
  import { tooltipGroup } from "./tooltip.svelte";
  import { logtail } from "./logtailStore.svelte";
  import { focusActivePane } from "./paneFocus";
  import HttpModal from "./HttpModal.svelte";
  import TunnelPopover from "./TunnelPopover.svelte";
  import LlmSharePopover from "./LlmSharePopover.svelte";
  import { mcpLevelTitle } from "./mcpLevel";
  import McpActivityPanel from "./McpActivityPanel.svelte";
  import { isMobile } from "./platform";
  import { toast } from "./toast.svelte.ts";
  import { connectionActions } from "./connectionActions.svelte";
  import { unwrapRaw, errMsg } from "./connectErrors";
  import { reopenLocalShell } from "./sessionSpec";
  import { endSession, kafkaTabs } from "./kafkaState.svelte";
  import KafkaPane from "./KafkaPane.svelte";
  import LocalShellOffer from "./LocalShellOffer.svelte";
  import { shellOffers } from "./shellReach.svelte";
  import DbPane from "./DbPane.svelte";
  import { dbTableEdits, dbTabs } from "./dbState.svelte";
  import { askShareMove, askShareOpen } from "./shareAsk";

  interface Props {
    tabId: string;
    node: PaneNode;
  }
  let { tabId, node }: Props = $props();

  const activePaneId = $derived(
    paneTabs.tabs.find((t) => t.tabId === tabId)?.activePaneId ?? ""
  );

  // True when this pane is one of several in a split tab, so it can be popped
  // out to its own tab ("ungroup this connection").
  const isInSplit = $derived(
    paneTabs.tabs.find((t) => t.tabId === tabId)?.root.kind === "split"
  );

  function popToOwnTab() {
    if (node.kind !== "pane") return;
    paneTabs.movePaneToOwnTab(tabId, node.id);
    focusActivePane();
  }

  // ----- Resize handle for split nodes -----

  let containerEl: HTMLDivElement | undefined = $state();
  let dragging = $state(false);

  function startDrag(e: PointerEvent) {
    if (node.kind !== "split") return;
    e.preventDefault();
    dragging = true;
    (e.target as HTMLElement).setPointerCapture(e.pointerId);
  }
  function onMove(e: PointerEvent) {
    if (!dragging || node.kind !== "split" || !containerEl) return;
    const rect = containerEl.getBoundingClientRect();
    const ratio =
      node.direction === "horizontal"
        ? (e.clientX - rect.left) / rect.width
        : (e.clientY - rect.top) / rect.height;
    paneTabs.setSplitRatio(tabId, node.id, ratio);
  }
  function endDrag(e: PointerEvent) {
    dragging = false;
    try {
      (e.target as HTMLElement).releasePointerCapture(e.pointerId);
    } catch {}
  }

  function activate() {
    if (node.kind !== "pane") return;
    paneTabs.setActivePane(tabId, node.id);
  }

  // ----- Per-leaf controls (split horizontally / vertically / close) -----

  async function splitLeaf(direction: "horizontal" | "vertical") {
    if (node.kind !== "pane") return;
    const tab = paneTabs.tabs.find((t) => t.tabId === tabId);
    if (!tab) return;
    // Reuse the same connection that the existing pane uses. sshReopen, not
    // sshConnect: a dynamic-inventory pane's connectionId is "dyn:<entryId>",
    // which sshConnect cannot resolve, so splitting one failed silently.
    const existingSession = sessions.tabs.find((s) => s.sessionId === node.sessionId);
    if (!existingSession) return;
    try {
      // A local shell has no connection to re-dial: open another shell
      // like it instead (sshReopen("") failed with "not found").
      if (existingSession.kind === "local") {
        const r = await reopenLocalShell(existingSession);
        paneTabs.splitPane(tabId, node.id, direction, r.sessionId);
        return;
      }
      // A split beside a Kafka / Database tab is a terminal on the host:
      // not "name (Kafka)". Beside a launcher it is the launcher again,
      // beside a persistent session a plain shell (reopenLike).
      const service = existingSession.kind === "kafka" || existingSession.kind === "db";
      const r = service
        ? { ...(await api.sshReopen(existingSession.connectionId)), name: tree.connectionById(existingSession.connectionId)?.name ?? existingSession.name, terminalSessionId: undefined }
        : await reopenLike(existingSession);
      sessions.add({
        sessionId: r.session_id,
        connectionId: existingSession.connectionId,
        name: r.name,
        hostname: existingSession.hostname,
        terminalSessionId: r.terminalSessionId,
        status: "connected",
      });
      paneTabs.splitPane(tabId, node.id, direction, r.session_id);
    } catch (e) {
      console.error("split failed", e);
      toast.err(`Split failed: ${unwrapRaw(String((e as any)?.message ?? e))}`);
    }
  }

  // ----- Drag-and-drop: accept a connection from the sidebar -----

  type DropZone = "left" | "right" | "top" | "bottom";
  let dropZone = $state<DropZone | null>(null);

  function getDropZone(e: DragEvent): DropZone | null {
    const rect = (e.currentTarget as HTMLElement).getBoundingClientRect();
    const x = (e.clientX - rect.left) / rect.width;
    const y = (e.clientY - rect.top) / rect.height;
    const edge = 0.3;
    if (x < edge) return "left";
    if (x > 1 - edge) return "right";
    if (y < edge) return "top";
    if (y > 1 - edge) return "bottom";
    return null;
  }

  function onDragOver(e: DragEvent) {
    if (!drag.active || node.kind !== "pane") return;
    // Don't allow a tab to drop onto its own pane.
    if (drag.tabId) {
      const srcTab = paneTabs.tabs.find((t) => t.tabId === drag.tabId);
      if (srcTab?.locked) return; // a VNC console owns its tab
      if (srcTab && paneTabs.findTabForSession(node.sessionId)?.tabId === srcTab.tabId) return;
    }
    const zone = getDropZone(e);
    dropZone = zone;
    if (zone) e.preventDefault();
  }

  function onDragLeave(e: DragEvent) {
    if (!e.relatedTarget || !(e.currentTarget as HTMLElement).contains(e.relatedTarget as Node)) {
      dropZone = null;
    }
  }

  // Cells edited in the database tables of these panes, not in a script yet.
  function unsentCells(n: PaneNode): number {
    if (n.kind === "split") return unsentCells(n.a) + unsentCells(n.b);
    return Object.entries(dbTableEdits).reduce((sum, [k, v]) => sum + (n.view === "db" && k.startsWith(n.sessionId + "\0") ? v : 0), 0);
  }

  async function onDrop(e: DragEvent) {
    e.preventDefault();
    const zone = dropZone;
    dropZone = null;
    if (node.kind !== "pane" || !zone) { drag.end(); return; }
    // Locked tabs (VNC consoles) refuse drops - they own the whole tab.
    if (paneTabs.tabs.find((t) => t.tabId === tabId)?.locked) { drag.end(); return; }

    // Tab-drag (existing session): move into the target pane.
    if (drag.tabId) {
      const sourceTabId = drag.tabId;
      let srcTab = paneTabs.tabs.find((t) => t.tabId === sourceTabId);
      if (srcTab?.locked) { drag.end(); return; }
      // Mark the drag consumed: the tab bar restores pre-drag focus only
      // when a drag ends WITHOUT a drop, and the source tab is removed
      // below anyway.
      drag.end(true);
      if (!srcTab) return;
      const target = node.id;
      if (unsentCells(srcTab.root) && !(await showConfirm({
        title: "Unsent changes",
        message: "Edited cells in this database tab are not in a script yet. Moving the tab drops them.",
        okLabel: "Move and drop",
        danger: true,
      }))) return;
      if (!(await askShareMove(tabId, [sourceTabId]))) return;
      srcTab = paneTabs.tabs.find((t) => t.tabId === sourceTabId); // it can have closed meanwhile
      if (!srcTab) return;
      const direction = (zone === "left" || zone === "right") ? "horizontal" : "vertical";
      const side = (zone === "right" || zone === "bottom") ? "b" : "a";
      if (!paneTabs.splitPane(tabId, target, direction, srcTab.root, side, srcTab.activePaneId)) return;
      paneTabs.removeTab(sourceTabId);
      if (paneTabs.tabs.length === 0) view.setTab("connections");
      return;
    }

    // Sidebar-drag path: new connection, new session.
    if (!drag.connectionId) { drag.end(); return; }
    const connId = drag.connectionId;
    drag.end();
    const conn = tree.connectionById(connId);
    if (!conn) return;

    const target = node.kind === "pane" ? node.sessionId : "";
    const targetGroups = broadcast.groupsOf(target);

    if (!(await askOpen([connId])) || !(await askShareOpen(tabId, conn.name))) return;
    const untrack = connectionActions.trackConnect(connId);
    try {
      const r = await api.sshConnect(connId);
      sessions.add({
        sessionId: r.session_id,
        connectionId: connId,
        name: conn.name,
        hostname: conn.hostname ?? "",
        status: "connected",
      });
      const direction = (zone === "left" || zone === "right") ? "horizontal" : "vertical";
      const side = (zone === "right" || zone === "bottom") ? "b" : "a";
      paneTabs.splitPane(tabId, node.id, direction, r.session_id, side);
      void broadcast.joinGroupsOf(target, targetGroups, r.session_id);
    } catch (err) {
      console.error("drop connect failed", err);
    } finally {
      untrack();
    }
  }

  const paneSession = $derived(
    node.kind === "pane" ? sessions.tabs.find((s) => s.sessionId === node.sessionId) : null
  );
  // Local PTY sessions have no SSH channel, so SFTP / tcpdump / HTTP
  // (which routes over SOCKS5 forwards) / broadcast / reconnect /
  // forward listing make no sense. Hide those toolbar groups when
  // this pane is a local shell.
  const isLocalPane = $derived(paneSession?.kind === "local");
  // Grant level of this pane's session ("" when not shared). Drives the robot
  // icon's colour + tooltip so the risk is legible without opening the popover.
  const llmLevel = $derived(
    paneSession?.status === "connected" ? mcpShared.levelOf(paneSession.sessionId) : ""
  );
  const llmTitle = $derived(mcpLevelTitle(llmLevel));
  // VNC consoles render noVNC full-bleed: no SSH channel, no PTY, and
  // the tab is locked to a single leaf. Hide SFTP / tcpdump / HTTP /
  // broadcast / split / forwards just like a local pane, plus the
  // split controls (the locked tab refuses them).
  const isVncPane = $derived(node.kind === "pane" && node.view === "vnc");
  // A Kafka tab: KafkaPane draws its own toolbar; the header keeps the LLM
  // share, the edit button and the layout group. It splits only when the
  // host is reached over SSH (a split opens a terminal on that host).
  const isKafkaPane = $derived(node.kind === "pane" && node.view === "kafka");
  const kafkaInfo = $derived(isKafkaPane && node.kind === "pane" ? kafkaTabs.get(node.sessionId) : undefined);
  // A Database tab: the same rules as a Kafka tab.
  const isDbPane = $derived(node.kind === "pane" && node.view === "db");
  const dbInfo = $derived(isDbPane && node.kind === "pane" ? dbTabs.get(node.sessionId) : undefined);
  const noSshPane = $derived(isLocalPane || isVncPane || isKafkaPane || isDbPane);
  const canSplit = $derived(
    !isVncPane && (!isKafkaPane || kafkaInfo?.transport === "tunnel") && (!isDbPane || dbInfo?.transport === "tunnel"),
  );

  // VNC console state surfaced from VncPane via $bindable + an onControls
  // callback, so the pane header can render the status pill + control
  // buttons inline (VncPane keeps only the screen). This is the
  // one-directional replacement for the old vncControls global registry:
  // VncPane writes these down its bindings, PaneNode only reads them and
  // invokes the handlers - no $effect republish, no read-back cycle (that
  // cycle froze the WebView; see test7/test8).
  let vncStatus = $state<"connecting" | "connected" | "error" | "disconnected" | "needpass">("connecting");
  let vncScaled = $state(true);
  let vncDotCursor = $state(true);
  let vncCtl = $state<{
    toggleScale: () => void;
    toggleDotCursor: () => void;
    sendCAD: () => void;
    reconnect: () => void;
  } | null>(null);
  // Whether the scrollback search bar is open for this pane's session, so
  // the header search button reflects it as an active toggle. Terminal
  // broadcasts terminal:searchstate on every open/close (button, Esc, ✕).
  let searchActive = $state(false);
  $effect(() => {
    const onState = (e: Event) => {
      const ce = e as CustomEvent<{ sessionId: string; open: boolean }>;
      if (node.kind === "pane" && ce.detail?.sessionId === node.sessionId) {
        searchActive = ce.detail.open;
      }
    };
    window.addEventListener("terminal:searchstate", onState);
    return () => window.removeEventListener("terminal:searchstate", onState);
  });

  const paneStatusColor = $derived(
    paneSession?.status === "connected"    ? "var(--green)" :
    paneSession?.status === "connecting"   ? "var(--yellow)" :
    paneSession?.status === "reconnecting" ? "var(--peach)" :
    paneSession?.status === "error"        ? "var(--red)" : "var(--overlay0)"
  );
  // Color tag resolved through the connection's folder ancestry.
  const paneTagColor = $derived(
    paneSession ? tree.resolveColorForConnection(paneSession.connectionId) : ""
  );

  // ---------- Quick-copy buttons ----------
  let copyHint = $state<string | null>(null);
  let copyHintTimer: ReturnType<typeof setTimeout> | null = null;
  // tcpdump capture lifetime is owned by the window-level tcpdump store
  // (see tcpdumpStore.svelte.ts) and the host mounted in TerminalArea -
  // NOT here. PaneNode is rebuilt on every layout mutation, so anything
  // capture-related mounted in this subtree would die on a split / SFTP
  // / drag. PaneNode only reads the store (for the toolbar chip) and
  // toggles it open. The derived below re-reads on store.version bumps.
  const tcpdumpMode = $derived(
    node.kind === "pane" ? tcpdump.modeOf(node.sessionId) : null,
  );
  const tcpdumpStats = $derived(
    node.kind === "pane" ? tcpdump.statsOf(node.sessionId) : null,
  );
  // Log tail store mode/stats, same window-level ownership as tcpdump.
  const logtailMode = $derived(
    node.kind === "pane" ? logtail.modeOf(node.sessionId) : null,
  );
  const logtailStats = $derived(
    node.kind === "pane" ? logtail.statsOf(node.sessionId) : null,
  );
  let showHttp = $state(false);
  // The same window the status bar opens from its CPU and disk readout.
  let statusStats = $state<{ sessionId: string; stats: ServerStats } | null>(null);
  let statusLoading = false; // a second answer would reopen a closed window
  async function openStatus() {
    if (node.kind !== "pane" || statusLoading) return;
    statusLoading = true;
    try {
      const sessionId = node.sessionId;
      const stats = await api.sshServerStats(sessionId);
      statusStats = stats && { sessionId, stats };
    } catch (e) {
      toast.err(`System status: ${errMsg(e)}`);
    } finally {
      statusLoading = false;
    }
  }
  // Header menus: Copy (host / user / password / ssh command) and Tools
  // (the one-host tools). One open at a time; any click elsewhere closes.
  let copyMenuOpen = $state(false);
  let toolsMenuOpen = $state(false);
  function closeHeaderMenus() {
    copyMenuOpen = false;
    toolsMenuOpen = false;
  }
  // Capture phase: the header's other buttons (LLM, tunnels) stop their
  // click from bubbling, so a plain window click listener never heard
  // them and the menu stayed open under the popover they opened.
  let copyAnchor: HTMLElement | undefined = $state();
  let toolsAnchor: HTMLElement | undefined = $state();
  function onPointerDownOutside(e: PointerEvent) {
    if (!copyMenuOpen && !toolsMenuOpen) return;
    const t = e.target as Node;
    if (copyAnchor?.contains(t) || toolsAnchor?.contains(t)) return;
    closeHeaderMenus();
  }
  // Opening one of the menus closes the header's popovers, and the other way
  // round, so only one thing hangs off the header at a time.
  // The header menus are position: fixed and placed from their button:
  // inside a split, every pane child clips with overflow: hidden, so an
  // absolute menu hanging past the pane's edge was cut off by it. Placed
  // under the button, right edges aligned, kept inside the window. A
  // fixed menu does not follow its button by itself, and the pane can
  // move without a window resize (a banner above it collapsing, a split
  // dragged), so while open it is placed again on every frame the
  // button (or the menu) moved or resized: one rect read per frame, only
  // while open.
  function headerMenu(node: HTMLElement) {
    let last = "";
    let raf = 0;
    const place = () => {
      const anchor = node.parentElement;
      if (!anchor) return;
      const r = anchor.getBoundingClientRect();
      const w = node.offsetWidth;
      const h = node.offsetHeight;
      const key = `${r.left},${r.top},${r.right},${r.bottom},${w},${h},${window.innerWidth},${window.innerHeight}`;
      if (key === last) return;
      last = key;
      const left = Math.max(4, Math.min(r.right - w, window.innerWidth - w - 4));
      let top = r.bottom + 4;
      if (top + h > window.innerHeight - 4) top = Math.max(4, r.top - h - 4);
      node.style.left = `${left}px`;
      node.style.top = `${top}px`;
    };
    const tick = () => {
      place();
      raf = requestAnimationFrame(tick);
    };
    tick();
    return { destroy: () => cancelAnimationFrame(raf) };
  }
  function openHeaderMenu(which: "copy" | "tools") {
    showLlmShare = false;
    showTunnels = false;
    const next = which === "copy" ? !copyMenuOpen : !toolsMenuOpen;
    closeHeaderMenus();
    if (which === "copy") copyMenuOpen = next;
    else toolsMenuOpen = next;
  }
  let showTunnels = $state(false);
  let showLlmShare = $state(false);
  let showLlmActivity = $state(false);

  // Live count of forwards that are currently listening on this
  // pane's session. Shown as a small badge on the tunnels button so
  // the user can tell at a glance whether something is up. Polled on
  // a slow interval (3s) only while the pane is mounted with an
  // active SSH session - no badge means "no live tunnels", not
  // "data missing". 3s is a deliberate compromise so 8 split panes
  // on different sessions don't fire 8 × 2s requests like the full
  // PortForwards view does; the badge only needs ballpark accuracy.
  let activeForwardCount = $state(0);
  // Something in the Tools menu is live on this pane: the Tools button
  // carries a dot so a background capture or tail is not lost in a menu.
  const toolsBusy = $derived(!!tcpdumpMode || !!logtailMode || activeForwardCount > 0);
  const toolsBusyText = $derived([
    tcpdumpMode ? "packet capture running" : "",
    logtailMode ? "log tail running" : "",
    activeForwardCount > 0 ? `${activeForwardCount} port forward${activeForwardCount === 1 ? "" : "s"} active` : "",
  ].filter(Boolean).join(", "));
  const paneCertDays = $derived(paneSession?.connectionId ? fleet.daysLeft(paneSession.connectionId) : null);
  $effect(() => {
    // Reset whenever the session under this pane changes.
    activeForwardCount = 0;
    const sid = paneSession?.kind !== "local" && paneSession?.status === "connected"
      ? paneSession.sessionId
      : "";
    if (!sid) return;
    let cancelled = false;
    async function tick() {
      try {
        const list = (await api.forwardsActive(sid)) ?? [];
        if (cancelled) return;
        activeForwardCount = list.filter((f) => f.state === "listening").length;
      } catch {
        if (cancelled) return;
        activeForwardCount = 0;
      }
    }
    tick();
    const h = setInterval(tick, 3000);
    return () => { cancelled = true; clearInterval(h); };
  });

  // Discover a capture this window didn't start. After a tab detach the
  // session lands in a new window whose tcpdump store is empty, but the
  // backend capture is still running (session-scoped). Ask the backend
  // once on connect; if a capture exists and the store doesn't know it,
  // register it as a background chip so the user sees it's live and can
  // restore/attach. Guarded so we don't re-add one the user just closed.
  $effect(() => {
    const sid = node.kind === "pane" && paneSession?.kind !== "local"
      && paneSession?.status === "connected" ? node.sessionId : "";
    if (!sid) return;
    if (tcpdump.modeOf(sid)) return; // already tracked in this window
    let cancelled = false;
    (async () => {
      try {
        const info = await api.tcpdumpActiveForSession(sid);
        if (cancelled || !info.dump_id) return;
        if (!tcpdump.modeOf(sid)) tcpdump.ensureMinimized(sid);
      } catch { /* no active capture */ }
    })();
    return () => { cancelled = true; };
  });

  function flashCopyHint(msg: string) {
    copyHint = msg;
    if (copyHintTimer) clearTimeout(copyHintTimer);
    copyHintTimer = setTimeout(() => { copyHint = null; }, 2200);
  }

  async function copyField(field: "username" | "hostname" | "ssh") {
    if (!paneSession) return;
    try {
      const info = await api.connectionCopyInfo(paneSession.connectionId);
      let val = "";
      let label = "";
      switch (field) {
        case "username": val = info.username; label = "Username"; break;
        case "hostname": val = info.hostname; label = "Host"; break;
        case "ssh":      val = info.ssh_command; label = "ssh command"; break;
      }
      if (!val) { flashCopyHint(`${label}: (empty)`); return; }
      await copyText(val, { toast: false });
      flashCopyHint(`${label} copied`);
    } catch (e: any) {
      flashCopyHint("Copy failed: " + errMsg(e));
    }
  }

  async function copyPassword() {
    if (!paneSession) return;
    try {
      const pw = await api.connectionRevealPassword(paneSession.connectionId);
      await copySensitive(pw, { toast: false });
      flashCopyHint("Password copied (clears in 30s)");
    } catch (e: any) {
      // The backend explains why in a full sentence (key auth, agent,
      // opkssh, no credential at all), so don't prefix it - "No password:
      // "foo" authenticates with an SSH key..." read like a stutter.
      // errMsg, not e.message: Wails wraps the Go error in a JSON envelope
      // and e.message IS that envelope, so the raw JSON reached the hint.
      flashCopyHint(errMsg(e));
    }
  }

  // Disconnect this leaf's session and start a fresh one against the
  // same connection. The pane tree's swapSessionId rebinds every leaf
  // that referenced the old id (covers the SFTP-shares-session case).
  function paneBroadcastTitle(): string {
    if (node.kind !== "pane") return "Add to default broadcast group";
    const groups = broadcast.groupsOf(node.sessionId).map((g) => g === "" ? "default" : g);
    if (groups.length === 0) return "Add to default broadcast group";
    return `In broadcast group${groups.length === 1 ? "" : "s"}: ${groups.join(", ")} - click to toggle default group`;
  }

  async function reconnectLeaf() {
    if (node.kind !== "pane") return;
    try {
      await connectionActions.reconnectSession(node.sessionId);
    } catch (e) {
      console.error("reconnect failed", e);
      toast.err(`Reconnect failed: ${unwrapRaw(String((e as any)?.message ?? e))}`);
    }
  }

  async function closeLeaf() {
    if (node.kind !== "pane") return;
    const sessionId = node.sessionId;
    // If a reconnect is in flight on this session, the X button cancels
    // the retry instead of closing - saves an extra modal and matches
    // the user's mental model (X = "stop whatever is happening").
    const sess = sessions.tabs.find((s) => s.sessionId === sessionId);
    if (sess?.status === "reconnecting") {
      try { await api.sshCancelReconnect(sessionId); } catch {}
      sessions.setStatus(sessionId, "disconnected", "cancelled");
      return;
    }
    // Remove the leaf first; only disconnect the underlying session if no
    // other leaf still references it (an SFTP split shares the session
    // with its sibling terminal pane).
    paneTabs.closePane(tabId, node.id);
    // Whatever pane/tab got promoted to active should also get keyboard
    // focus - without this the focus dies with the unmounted xterm and
    // the user has to click before typing.
    if (paneTabs.tabs.length > 0) focusActivePane();
    if (paneTabs.countLeavesForSession(sessionId) === 0) {
      // Session is going away entirely - tear down any background capture
      // for it too (the overlay lives up in TerminalArea now, keyed by
      // sessionId, so closing a pane doesn't otherwise reach it). If the
      // session survives in a sibling pane (SFTP split), the capture
      // stays - closing one side of a split must not kill it.
      tcpdump.close(sessionId);
      sessions.startClosing(sessionId); // a reconnect that succeeds now would rename it
      try {
        await endSession(sessionId, sess?.kind);
      } catch {}
      sessions.remove(sessionId);
    }
  }
</script>

<svelte:window onpointerdowncapture={onPointerDownOutside} onkeydown={(e) => { if (e.key === "Escape") closeHeaderMenus(); }} />

{#if node.kind === "pane"}
  {@const isActive = node.id === activePaneId}
  <div
    class="pane"
    class:active={isActive}
    class:tagged={!!paneTagColor}
    style:--pane-tag={paneTagColor || "transparent"}
    onclick={activate}
    role="presentation"
    ondragover={onDragOver}
    ondragleave={onDragLeave}
    ondrop={onDrop}
  >
    <div class="pane-title" style:--tag-color={paneTagColor || "transparent"}>
      {#if paneTagColor}<span class="tag-strip"></span>{/if}
      <span class="pane-dot" style="background: {paneStatusColor}"></span>
      <span class="pane-name">{paneSession?.name ?? "…"}</span>
      {#if paneSession?.hostname}
        <span class="pane-host">{paneSession.hostname}</span>
      {/if}
      {#if paneSession?.networkVia}
        <span class="vpn-badge" title="First hop dials through network profile '{paneSession.networkVia}'">
          <IconVpn size={10} /> {paneSession.networkVia}
        </span>
      {/if}
      {#if paneSession?.status === "reconnecting"}
        <span class="reconnecting" title={paneSession.statusHint}>
          ↻ reconnect {paneSession.reconnectAttempt}/{paneSession.reconnectMaxAttempts}
          {#if paneSession.reconnectDelay !== undefined}
            in {paneSession.reconnectDelay}s
          {/if}
        </span>
      {:else if paneSession?.status === "disconnected"}
        {#if paneSession.statusHint}
          <span class="disc-hint">- {paneSession.statusHint}</span>
        {/if}
        {#if !noSshPane}
          <button
            class="reconnect-inline"
            title="Reconnect (open a fresh SSH session)"
            onclick={(e) => { e.stopPropagation(); reconnectLeaf(); }}
          ><IconRotateCw size={12} /> Reconnect</button>
          {#if paneSession.connectionId && tree.connectionById(paneSession.connectionId)}
            <button
              class="reconnect-inline quiet"
              title="Try the VPN, every jump host and the login one by one, and see where it stops"
              onclick={(e) => { e.stopPropagation(); void connectionCheck.open(paneSession!.connectionId); }}
            ><IconActivity size={12} /> Check connection</button>
          {/if}
        {/if}
      {/if}
      <div class="pane-actions" use:tooltipGroup>
        <!-- Menu group: SSH only. Copy (the four copies that used to be four
             icons) and Tools (the one-host tools, desktop only) as labelled
             dropdowns side by side; the one-click icons follow. -->
        {#if !noSshPane}
          <div class="action-group">
            <div class="tunnel-anchor" bind:this={copyAnchor}>
              <button
                class="cp"
                class:open={copyMenuOpen}
                title="Copy host, user, password or ssh command"
                aria-haspopup="menu"
                aria-expanded={copyMenuOpen}
                onclick={(e) => { e.stopPropagation(); openHeaderMenu("copy"); }}
              >Copy<IconChevronDown size={10} /></button>
              {#if copyMenuOpen}
                <div class="hdr-menu" role="menu" use:headerMenu>
                  <button role="menuitem" class="c-host" onclick={(e) => { e.stopPropagation(); copyMenuOpen = false; copyField("hostname"); }}><IconHost size={13} />Copy host</button>
                  <button role="menuitem" class="c-user" onclick={(e) => { e.stopPropagation(); copyMenuOpen = false; copyField("username"); }}><IconUser size={13} />Copy username</button>
                  <button role="menuitem" class="c-pass" onclick={(e) => { e.stopPropagation(); copyMenuOpen = false; copyPassword(); }}><IconLock size={13} />Copy password <span class="hint">clears after 30s</span></button>
                  <button role="menuitem" class="c-ssh" onclick={(e) => { e.stopPropagation(); copyMenuOpen = false; copyField("ssh"); }}><IconClipboardCopy size={13} />Copy ssh command</button>
                </div>
              {/if}
            </div>
            <!-- An SFTP pane shares its session with the terminal next to it,
                 whose header already carries Tools. -->
            {#if !isMobile && node.view !== "sftp"}
            <div class="tunnel-anchor" bind:this={toolsAnchor}>
              <button
                class="tools"
                class:open={toolsMenuOpen}
                class:has-active={toolsBusy}
                title={toolsBusy ? `Tools - ${toolsBusyText}` : "Tools: disk usage and system status, packet capture, log tail, HTTP request, TLS certificate, port forwards"}
                aria-haspopup="menu"
                aria-expanded={toolsMenuOpen}
                onclick={(e) => { e.stopPropagation(); openHeaderMenu("tools"); }}
              >Tools<IconChevronDown size={10} />{#if toolsBusy}<span class="busy-dot"></span>{/if}</button>
              {#if toolsMenuOpen}
                <div class="hdr-menu" role="menu" use:headerMenu>
                  <div class="menu-head">Watch</div>
                  <button role="menuitem" class="c-status" disabled={paneSession?.status !== "connected"} onclick={(e) => { e.stopPropagation(); toolsMenuOpen = false; void openStatus(); }}>
                    <IconDisk size={13} />Disk usage, system status
                  </button>
                  <button role="menuitem" class="c-logtail" onclick={(e) => { e.stopPropagation(); toolsMenuOpen = false; logtail.open(node.sessionId); }}>
                    <IconFile size={13} />Log tail
                    {#if logtailMode === "minimized" && logtailStats}<span class="hint live">running · {logtailStats.lines} lines</span>{:else if logtailMode === "open"}<span class="hint live">open</span>{/if}
                  </button>
                  <button role="menuitem" class="c-tcpdump" onclick={(e) => { e.stopPropagation(); toolsMenuOpen = false; tcpdump.open(node.sessionId); }}>
                    <IconActivity size={13} />Packet capture
                    {#if tcpdumpMode === "minimized" && tcpdumpStats}<span class="hint live">running · {tcpdumpStats.packets} pkts</span>{:else if tcpdumpMode === "open"}<span class="hint live">open</span>{/if}
                  </button>
                  <div class="menu-sep"></div>
                  <div class="menu-head">Network</div>
                  <button role="menuitem" class="c-http" onclick={(e) => { e.stopPropagation(); toolsMenuOpen = false; showHttp = true; }}><IconGlobe size={13} />HTTP / SOAP request</button>
                  {#if paneSession?.connectionId && tree.connectionById(paneSession.connectionId)}
                    <button role="menuitem" class="c-tls" onclick={(e) => {
                      e.stopPropagation();
                      toolsMenuOpen = false;
                      const c = tree.connectionById(paneSession!.connectionId)!;
                      fleet.show({ tool: "tls", ids: [c.id], label: c.name });
                    }}>
                      <IconShieldCheck size={13} />TLS certificate
                      {#if paneCertDays !== null}<span class="hint" class:warn={paneCertDays < TLS_WARN_DAYS}>{paneCertDays < 0 ? "expired" : `${paneCertDays} days left`}</span>{/if}
                    </button>
                  {/if}
                  <button role="menuitem" class="c-tunnels" onclick={(e) => { e.stopPropagation(); toolsMenuOpen = false; showTunnels = true; }}>
                    <IconTunnel size={13} />Port forwards
                    {#if activeForwardCount > 0}<span class="hint live">{activeForwardCount} active</span>{/if}
                  </button>
                </div>
              {/if}
              {#if showTunnels && paneSession}
                <TunnelPopover
                  connectionId={paneSession.connectionId}
                  sessionId={paneSession.status === "connected" ? paneSession.sessionId : ""}
                  onClose={() => (showTunnels = false)}
                />
              {/if}
            </div>
            {/if}
          </div>
        {/if}

        <!-- Tools group: SSH only. Hidden on mobile - SFTP split, tcpdump,
             HTTP probe and tunnels are advanced desktop workflows that don't
             fit a phone toolbar. Snippets and SFTP stay one click; the
             one-host tools live in the Tools menu to the left. -->
        {#if !noSshPane && !isMobile}
          <div class="action-group">
            {#if node.view !== "sftp"}
            <button
              class="snippets"
              title="Snippets - send a saved command (Ctrl+Shift+P)"
              onclick={(e) => {
                e.stopPropagation();
                window.dispatchEvent(new CustomEvent("open-snippet-palette"));
              }}
            ><IconClipboardCopy size={13} /></button>
              <button
                class="openSftp"
                title="Open SFTP browser on the same session (split right)"
                onclick={(e) => {
                  e.stopPropagation();
                  paneTabs.splitPaneShareSession(tabId, node.id, "horizontal", "sftp", "b");
                }}
              ><IconFolder size={13} /></button>
            {/if}
            <div class="tunnel-anchor">
              {#if mcpBridge.enabled && node.view !== "sftp"}
              <button
                class="llm-share"
                class:has-active={llmLevel !== ""}
                class:lvl-run={llmLevel === "read-run"}
                class:lvl-yolo={llmLevel === "read-run-yolo"}
                title={llmTitle}
                onclick={(e) => { e.stopPropagation(); showLlmShare = !showLlmShare; }}
              >
                <IconBot size={13} />
              </button>
              {/if}
              {#if showLlmShare}
                <LlmSharePopover
                  sessionId={paneSession?.status === "connected" ? paneSession.sessionId : ""}
                  onClose={() => (showLlmShare = false)}
                  onViewActivity={() => { showLlmShare = false; showLlmActivity = true; }}
                />
              {/if}
              {#if showLlmActivity && paneSession}
                <McpActivityPanel
                  sessionId={paneSession.status === "connected" ? paneSession.sessionId : ""}
                  onClose={() => (showLlmActivity = false)}
                />
              {/if}
            </div>
            <button
              class="edit-conn"
              title="Edit this connection (jump to its settings in the tree)"
              onclick={(e) => {
                e.stopPropagation();
                if (paneSession?.connectionId) view.reveal("connection", paneSession.connectionId);
              }}
            ><IconSettings size={13} /></button>
          </div>

          <!-- Session group: search + broadcast + reconnect -->
          <div class="action-group">
            {#if node.view !== "sftp"}
              <button
                class="search-btn"
                class:active={searchActive}
                title="Search the scrollback (Ctrl+Shift+F)"
                onclick={(e) => {
                  e.stopPropagation();
                  if (node.kind === "pane") {
                    window.dispatchEvent(new CustomEvent("terminal:search", { detail: { sessionId: node.sessionId } }));
                  }
                }}
              ><IconSearch size={13} /></button>
            {/if}
            <button
              class="bcast-btn"
              class:active={node.kind === "pane" && broadcast.hasInAnyGroup(node.sessionId)}
              title={paneBroadcastTitle()}
              onclick={(e) => {
                e.stopPropagation();
                if (node.kind === "pane") broadcast.toggle(node.sessionId);
              }}
            ><IconBroadcast size={13} /></button>
            <button class="reconnect" title="Reconnect (disconnect + open fresh session)" onclick={(e) => { e.stopPropagation(); reconnectLeaf(); }}><IconRotateCw size={13} /></button>
          </div>
        {/if}

        <!-- Local-shell group: the SSH toolbar is hidden for a local pane, but
             broadcast fan-out and scrollback search apply to a local PTY too.
             (SFTP / tcpdump / HTTP / tunnels / copy-host stay SSH-only; LLM
             share needs a side-channel a local shell doesn't have, so it's
             not offered here.) -->
        {#if isLocalPane && !isMobile}
          <div class="action-group">
            <button
              class="search-btn"
              class:active={searchActive}
              title="Search the scrollback (Ctrl+Shift+F)"
              onclick={(e) => {
                e.stopPropagation();
                if (node.kind === "pane") {
                  window.dispatchEvent(new CustomEvent("terminal:search", { detail: { sessionId: node.sessionId } }));
                }
              }}
            ><IconSearch size={13} /></button>
            <button
              class="bcast-btn"
              class:active={node.kind === "pane" && broadcast.hasInAnyGroup(node.sessionId)}
              title={paneBroadcastTitle()}
              onclick={(e) => {
                e.stopPropagation();
                if (node.kind === "pane") broadcast.toggle(node.sessionId);
              }}
            ><IconBroadcast size={13} /></button>
          </div>
        {/if}

        <!-- VNC console group: status pill + console controls, inline in the
             pane header so VncPane keeps the full area for the screen. State
             flows up from VncPane via $bindable; handlers via onControls. No
             reactive republish (the registry version froze the WebView). -->
        {#if isVncPane && vncCtl}
          <span
            class="vnc-pill"
            class:ok={vncStatus === "connected"}
            class:err={vncStatus === "error"}
          >
            {#if vncStatus === "connecting"}Connecting...
            {:else if vncStatus === "connected"}Connected
            {:else if vncStatus === "disconnected"}Disconnected
            {:else if vncStatus === "needpass"}Password required
            {:else}Error{/if}
          </span>
          <div class="action-group">
            <button
              class="word"
              class:active={vncScaled}
              title="Toggle fit-to-window scaling"
              onclick={(e) => { e.stopPropagation(); vncCtl?.toggleScale(); }}
            >{vncScaled ? "Fit" : "1:1"}</button>
            <button
              class="word"
              class:active={vncDotCursor}
              title="Show a dot cursor when the server sends none"
              onclick={(e) => { e.stopPropagation(); vncCtl?.toggleDotCursor(); }}
            >Dot</button>
            <button
              class="word"
              disabled={vncStatus !== "connected"}
              title="Send Ctrl+Alt+Del"
              onclick={(e) => { e.stopPropagation(); vncCtl?.sendCAD(); }}
            >C-A-D</button>
            <button
              title="Reconnect"
              onclick={(e) => { e.stopPropagation(); vncCtl?.reconnect(); }}
            ><IconRotateCw size={13} /></button>
          </div>
        {/if}

        <!-- Kafka group: transport + security badges, LLM share, edit. -->
        {#if (isKafkaPane && kafkaInfo) || (isDbPane && dbInfo)}
          {#if kafkaInfo}
          <span class="kafka-badge" title="Brokers: {kafkaInfo.bootstrap.join(', ')}">
            {kafkaInfo.transport === "tunnel" ? "via SSH" : kafkaInfo.transport.startsWith("jump:") ? `via ${kafkaInfo.transport.slice(5)}` : "direct"}
            {#if kafkaInfo.security !== "plaintext"} · {kafkaInfo.security}{/if}
          </span>
          {#if kafkaInfo.read_only}
            <span class="kafka-badge ro" title="Writes are refused on this connection (Kafka read-only)">read-only</span>
          {/if}
          {:else if dbInfo}
          <span class="kafka-badge" title="{dbEngineInfo(dbInfo.engine).short} at {dbInfo.addr} as {dbInfo.user}">
            {dbInfo.transport === "tunnel" ? "via SSH" : dbInfo.transport.startsWith("jump:") ? `via ${dbInfo.transport.slice(5)}` : "direct"}
            {#if dbInfo.tls !== "disable"} · TLS{/if}
          </span>
          {#if dbInfo.read_only}
            <span class="kafka-badge ro" title="Writes are refused on this connection (database read-only)">read-only</span>
          {/if}
          {/if}
          <div class="action-group">
            <div class="tunnel-anchor">
              {#if mcpBridge.enabled && !isMobile}
              <button
                class="llm-share"
                class:has-active={llmLevel !== ""}
                class:lvl-run={llmLevel === "read-run"}
                class:lvl-yolo={llmLevel === "read-run-yolo"}
                title={llmTitle}
                onclick={(e) => { e.stopPropagation(); showLlmShare = !showLlmShare; }}
              >
                <IconBot size={13} />
              </button>
              {/if}
              {#if showLlmShare && node.kind === "pane"}
                <LlmSharePopover
                  sessionId={node.sessionId}
                  onClose={() => (showLlmShare = false)}
                  onViewActivity={() => { showLlmShare = false; showLlmActivity = true; }}
                />
              {/if}
              {#if showLlmActivity && node.kind === "pane"}
                <McpActivityPanel sessionId={node.sessionId} onClose={() => (showLlmActivity = false)} />
              {/if}
            </div>
            <button
              class="edit-conn"
              title="Edit this connection (jump to its settings in the tree)"
              onclick={(e) => {
                e.stopPropagation();
                if (paneSession?.connectionId) view.reveal("connection", paneSession.connectionId);
              }}
            ><IconSettings size={13} /></button>
          </div>
        {/if}

        <!-- Layout group. VNC tabs are locked to one full leaf: no splits.
             Splits are hidden on mobile (a phone has no room for side-by-side
             panes); the close button stays. -->
        <div class="action-group">
          {#if canSplit && !isMobile}
            <button title="Split right" onclick={(e) => { e.stopPropagation(); splitLeaf("horizontal"); }}><IconSplitH size={13} /></button>
            <button title="Split down"  onclick={(e) => { e.stopPropagation(); splitLeaf("vertical"); }}><IconSplitV size={13} /></button>
          {/if}
          {#if isInSplit && !isMobile}
            <button title="Move this pane to its own tab" onclick={(e) => { e.stopPropagation(); popToOwnTab(); }}><IconPopOut size={13} /></button>
          {/if}
          <button title="Close pane"  class="close" onclick={(e) => { e.stopPropagation(); closeLeaf(); }}><IconX size={13} /></button>
        </div>
      </div>
    </div>
    {#if copyHint}
      <div class="copy-hint">{copyHint}</div>
    {/if}
    <!-- data-session lets a sibling pane (the SFTP browser's "cd here")
         find this session's terminal to focus it; the view attribute keeps
         it from targeting an SFTP or VNC pane sharing the same session. -->
    <div class="term-wrap" class:offers={shellOffers[node.sessionId]} data-session={node.sessionId} data-view={node.view ?? "term"}>
      {#if node.view === "sftp"}
        <SftpPane sessionId={node.sessionId} paneId={node.id} />
      {:else if node.view === "kafka"}
        <KafkaPane sessionId={node.sessionId} />
      {:else if node.view === "db"}
        <DbPane sessionId={node.sessionId} />
      {:else if node.view === "vnc"}
        <VncPane
          sessionId={node.sessionId}
          bind:status={vncStatus}
          bind:scaled={vncScaled}
          bind:dotCursor={vncDotCursor}
          onControls={(c) => (vncCtl = c)}
        />
      {:else}
        {#if shellOffers[node.sessionId]}<LocalShellOffer sessionId={node.sessionId} />{/if}
        <div class="term-room"><Terminal sessionId={node.sessionId} active={paneTabs.activeTabId === tabId} /></div>
      {/if}
    </div>
    {#if dropZone}
      <div class="drop-indicator {dropZone}"></div>
    {/if}
    {#if statusStats && node.kind === "pane" && statusStats.sessionId === node.sessionId}
      <ServerStatusModal initial={statusStats.stats} connName={paneSession?.name ?? ""} sessionId={node.sessionId}
        connectionId={paneSession?.connectionId ?? ""} onClose={() => (statusStats = null)} />
    {/if}
    {#if showHttp && node.kind === "pane"}
      <HttpModal sessionId={node.sessionId} onClose={() => (showHttp = false)} />
    {/if}
  </div>
{:else}
  <div
    class="split"
    class:dragging
    class:horizontal={node.direction === "horizontal"}
    class:vertical={node.direction === "vertical"}
    style:--ratio={node.ratio}
    bind:this={containerEl}
  >
    <div class="child a">
      <PaneNodeSelf {tabId} node={node.a} />
    </div>
    <div
      class="handle"
      role="separator"
      aria-orientation={node.direction === "horizontal" ? "vertical" : "horizontal"}
      onpointerdown={startDrag}
      onpointermove={onMove}
      onpointerup={endDrag}
      onpointercancel={endDrag}
    ></div>
    <div class="child b">
      <PaneNodeSelf {tabId} node={node.b} />
    </div>
  </div>
{/if}

<style>
  .pane {
    display: grid;
    grid-template-rows: 22px 1fr;
    width: 100%;
    height: 100%;
    border: 1px solid transparent;
    box-sizing: border-box;
    position: relative;
  }
  /* Color tag rendered as a 3px left strip on the whole pane -
     mirrors how sidebar tree rows mark environment (prod/staging
     /dev) and keeps the signal visible while you read the
     terminal output. Inset shadow avoids reflow vs. an extra
     border. */
  .pane.tagged {
    box-shadow: inset 3px 0 0 var(--pane-tag);
  }
  .pane.active {
    border-color: var(--blue)55;
  }
  .pane-title {
    display: flex;
    align-items: center;
    gap: 0.3rem;
    padding: 0 0.4rem;
    background: var(--crust);
    border-bottom: 1px solid var(--surface0);
    font-size: var(--fs-sm);
    min-width: 0;
    user-select: none;
  }
  .pane-dot {
    flex-shrink: 0;
    width: 6px;
    height: 6px;
    border-radius: 50%;
  }
  .tag-strip {
    flex-shrink: 0;
    width: 3px;
    align-self: stretch;
    margin: 0 0.1rem 0 -0.2rem;
    background: var(--tag-color);
    border-radius: var(--r-sm);
  }
  .pane-name {
    font-weight: 500;
    color: var(--text);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    min-width: 0;
  }
  .kafka-badge {
    font-size: var(--fs-xs);
    padding: 0 0.35rem;
    border-radius: var(--r-sm);
    background: var(--surface0);
    color: var(--subtext0);
    white-space: nowrap;
  }
  .kafka-badge.ro { color: var(--peach-text); }
  /* VNC status pill in the header (connected / connecting / error). */
  .vnc-pill {
    font-size: var(--fs-xs);
    color: var(--overlay1);
    white-space: nowrap;
    flex-shrink: 0;
  }
  .vnc-pill.ok { color: var(--green-text); }
  .vnc-pill.err { color: var(--red-text); }
  .reconnecting {
    color: var(--peach-text);
    font-size: var(--fs-xs);
    margin-left: 0.4rem;
    flex-shrink: 0;
  }
  .disc-hint {
    color: var(--red-text);
    font-size: var(--fs-xs);
    margin-left: 0.3rem;
  }
  .reconnect-inline {
    display: inline-flex;
    align-items: center;
    gap: 0.3rem;
    margin-left: 0.5rem;
    padding: 0.15rem 0.5rem;
    background: var(--primary);
    color: var(--on-accent);
    border: 0;
    border-radius: var(--r-sm);
    cursor: pointer;
    font: inherit;
    font-size: var(--fs-xs);
    font-weight: 600;
  }
  .reconnect-inline:hover { background: var(--sapphire); }
  .reconnect-inline.quiet { background: var(--surface0); color: var(--text); }
  .reconnect-inline.quiet:hover { background: var(--surface1); }
  .pane-host {
    color: var(--overlay0);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    flex-shrink: 1;
    min-width: 0;
  }
  .vpn-badge {
    display: inline-flex;
    align-items: center;
    gap: 0.2rem;
    font-size: var(--fs-xs);
    font-weight: 600;
    padding: 0.02rem 0.4rem;
    border-radius: 999px;
    background: color-mix(in srgb, var(--mauve, #b675f0) 22%, transparent);
    color: var(--mauve, #b675f0);
    white-space: nowrap;
    flex-shrink: 0;
  }
  .pane-actions {
    margin-left: auto;
    display: flex;
    align-items: center;
    gap: 0.5rem;
    flex-shrink: 0;
  }
  .action-group {
    display: flex;
    gap: 1px;
    padding-right: 0.5rem;
    border-right: 1px solid var(--surface0);
  }
  .action-group:last-child {
    padding-right: 0;
    border-right: 0;
  }
  /* Broadcast button gets an orange tint by default + brighter when
     active so the eye finds it without the icon. */
  .pane-actions button.bcast-btn { color: var(--peach-text); }
  .pane-actions button.bcast-btn.active {
    background: var(--peach);
    color: var(--on-accent);
  }
  .pane-actions button {
    background: transparent;
    /* Default a touch brighter than before (var(--overlay0) was the bug user
       called out - washed out grey on a near-black bar). Accent
       modifiers below colour each action so the eye can find Host /
       User / Password / Copy without reading the icon. */
    color: var(--subtext0);
    border: none;
    border-radius: var(--r-sm);
    width: 20px;
    height: 18px;
    font-size: var(--fs-sm);
    cursor: pointer;
    padding: 0;
    display: flex;
    align-items: center;
    justify-content: center;
  }
  .pane-actions button:hover {
    background: var(--surface0);
    color: var(--text);
  }
  /* Semantic accents - Catppuccin palette */
  .pane-actions button.openSftp  { color: var(--yellow-text); }
  .pane-actions button.reconnect { color: var(--teal-text); }
  @keyframes td-pulse { 0%,100% { opacity: 1; } 50% { opacity: 0.3; } }
  .pane-actions button.snippets  { color: var(--yellow-text); }
  /* Robot colour encodes the grant level, so the risk is visible without
     opening the popover: blue = read-only (the default share), yellow =
     read + run (each command still gated), red = auto-run/YOLO (only
     catastrophic commands prompt). Matches the popover's own accents. */
  .pane-actions button.llm-share.has-active { color: var(--blue-text); }
  .pane-actions button.llm-share.lvl-run { color: var(--yellow-text); }
  .pane-actions button.llm-share.lvl-yolo { color: var(--red-text); }
  .tunnel-anchor { position: relative; display: inline-flex; }
  /* Labelled dropdowns: text, not an icon, so they read as menus. */
  .pane-actions button.cp, .pane-actions button.tools {
    width: auto; padding: 0 4px 0 6px; gap: 2px; position: relative;
    font-size: var(--fs-xs); color: var(--subtext1, var(--text));
  }
  .pane-actions button.word { width: auto; min-width: 20px; padding: 0 5px; font-size: var(--fs-xs); white-space: nowrap; }
  .pane-actions .tunnel-anchor + .tunnel-anchor { margin-left: 2px; }
  .pane-actions button.cp.open, .pane-actions button.tools.open { background: var(--surface0); color: var(--text); }
  .busy-dot {
    position: absolute; top: 1px; right: 1px; width: 5px; height: 5px; border-radius: 50%;
    background: var(--green); animation: td-pulse 1.4s ease-in-out infinite;
  }
  .hdr-menu {
    position: fixed; z-index: 60; min-width: 13.5rem;
    background: var(--mantle); border: 1px solid var(--surface1); border-radius: var(--r-md);
    box-shadow: 0 10px 28px rgba(0, 0, 0, 0.4); padding: 0.25rem;
    display: flex; flex-direction: column;
  }
  .pane-actions .hdr-menu button {
    width: 100%; height: auto; justify-content: flex-start; gap: 0.5rem;
    padding: 0.32rem 0.55rem; font-size: var(--fs-sm); color: var(--text); white-space: nowrap;
  }
  .pane-actions .hdr-menu button :global(svg) { color: var(--subtext0); flex-shrink: 0; }
  /* Each entry keeps the accent its toolbar icon had, so the eye still
     finds Host / Password / Capture by colour. */
  .pane-actions .hdr-menu button.c-host :global(svg) { color: var(--blue); }
  .pane-actions .hdr-menu button.c-user :global(svg) { color: var(--mauve); }
  .pane-actions .hdr-menu button.c-pass :global(svg) { color: var(--peach); }
  .pane-actions .hdr-menu button.c-ssh :global(svg) { color: var(--green); }
  .pane-actions .hdr-menu button.c-logtail :global(svg) { color: var(--teal); }
  .pane-actions .hdr-menu button.c-tcpdump :global(svg) { color: var(--pink); }
  .pane-actions .hdr-menu button.c-http :global(svg) { color: var(--sapphire); }
  .pane-actions .hdr-menu button.c-tls :global(svg) { color: var(--green); }
  .pane-actions .hdr-menu button.c-tunnels :global(svg) { color: var(--lavender); }
  .hdr-menu .hint { margin-left: auto; padding-left: 0.8rem; font-size: var(--fs-xs); color: var(--subtext0); }
  .hdr-menu .hint.live { color: var(--green-text); }
  .hdr-menu .hint.warn { color: var(--yellow-text); }
  .menu-head { padding: 0.3rem 0.55rem 0.15rem; font-size: var(--fs-xs); letter-spacing: 0.08em; text-transform: uppercase; color: var(--subtext0); }
  .menu-sep { height: 1px; background: var(--surface0); margin: 0.2rem 0.3rem; }
  .pane-actions button.close:hover {
    background: var(--red);
    color: var(--on-accent);
  }
  .pane-actions button.active {
    background: var(--peach);
    color: var(--on-accent);
  }
  .pane-actions button.active:hover { background: #f9c89a; }
  /* Search toggle active = a calmer blue, so it doesn't read as the
     broadcast (peach) active state. */
  .pane-actions button.search-btn.active {
    background: var(--blue);
    color: var(--on-accent);
  }
  .pane-actions button.cp { font-size: var(--fs-xs); }
  .copy-hint {
    position: absolute;
    top: 26px;
    right: 6px;
    background: var(--mantle);
    border: 1px solid var(--surface0);
    border-radius: var(--r-sm);
    padding: 0.4rem 0.6rem;
    font-size: var(--fs-sm);
    color: var(--green-text);
    z-index: 10;
    box-shadow: 0 2px 6px rgba(0,0,0,0.4);
    /* "copied" is two words, but the no-password explanation is a
       sentence - cap it and wrap rather than running off the pane.
       0.72rem was sized for the two-word case and left a sentence
       genuinely hard to read against the toolbar. */
    max-width: min(380px, calc(100% - 12px));
    white-space: normal;
    line-height: 1.4;
  }

  .term-wrap {
    position: relative;
    overflow: hidden;
    min-height: 0;
  }
  .term-room { height: 100%; }
  .term-wrap.offers { display: flex; flex-direction: column; }
  .term-wrap.offers .term-room { flex: 1 1 0; min-height: 0; }

  .drop-indicator {
    position: absolute;
    background: rgba(137, 180, 250, 0.22);
    border: 2px solid var(--blue);
    pointer-events: none;
    z-index: 20;
    border-radius: var(--r-sm);
  }
  .drop-indicator.left   { top: 0; left: 0;   width: 50%; height: 100%; }
  .drop-indicator.right  { top: 0; right: 0;  width: 50%; height: 100%; }
  .drop-indicator.top    { top: 0; left: 0;   width: 100%; height: 50%; }
  .drop-indicator.bottom { bottom: 0; left: 0; width: 100%; height: 50%; }

  .split {
    display: grid;
    width: 100%;
    height: 100%;
  }
  .split.horizontal {
    grid-template-columns: var(--ratio_pct) 5px 1fr;
    --ratio_pct: calc(var(--ratio) * 100%);
  }
  .split.vertical {
    grid-template-rows: var(--ratio_pct) 5px 1fr;
    --ratio_pct: calc(var(--ratio) * 100%);
  }
  .child {
    overflow: hidden;
    min-width: 0;
    min-height: 0;
  }
  .handle {
    background: var(--surface0);
    user-select: none;
  }
  .split.horizontal .handle {
    cursor: col-resize;
  }
  .split.vertical .handle {
    cursor: row-resize;
  }
  .handle:hover,
  .split.dragging .handle {
    background: var(--blue);
  }
</style>
