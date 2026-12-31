<script lang="ts">
  import { showHiddenIn } from "./lib/hiddenText";
  import { askOpen } from "./lib/askOpen";
  import { dismiss } from "./lib/dismiss";
  import { terminalSessionRow, treeSessions } from "./lib/treeSessions.svelte";
  import { treeBookmarks } from "./lib/treeBookmarks.svelte";
  import { lastChecks } from "./lib/credentialLogins";
  import { tree, credentials, view, sessions, paneTabs, drag, hostKeyStore, authPromptStore, mcpApprovalStore, mcpShared, mcpBridge, shareApprovalStore, shareShared, shareBridge, decodePaneLayoutsMulti, closedTabs, selection, type HostKeyChallenge } from "./lib/stores.svelte";
  import { networkProfiles } from "./lib/networkProfiles.svelte";
  import { workspaces } from "./lib/workspaces.svelte";
  import { isMobile } from "./lib/platform";
  import { installMobileBackNav } from "./lib/mobileBackNav";
  import { installNavigationGuard } from "./lib/navigationGuard";
  import { installMiddleClickGuard } from "./lib/middleClickGuard";
  import { api } from "./lib/api";
  import { errMsg as humanError } from "./lib/connectErrors";
  import { EventsOn } from "./lib/wailsRuntime";
  import { catalogs } from "./lib/catalog.svelte";
  import { openCatalogLink } from "./lib/catalogOpenLink";
  import { acceptTabDrag, reconstructTabFromPayload, TAB_DRAG_TYPE } from "./lib/tabTransfer";
  import { focusActivePane } from "./lib/paneFocus";
  import Sidebar from "./lib/Sidebar.svelte";
  import DetailPane from "./lib/DetailPane.svelte";
  import CredentialList from "./lib/CredentialList.svelte";
  import CredentialDetail from "./lib/CredentialDetail.svelte";
  import CredentialCreate from "./lib/CredentialCreate.svelte";
  import TerminalArea from "./lib/TerminalArea.svelte";
  import VaultGate from "./lib/VaultGate.svelte";
  import { vaultState } from "./lib/vaultState.svelte";
  import { broadcast } from "./lib/broadcast.svelte";
  import { recording, recordingsModal } from "./lib/recording.svelte";
  import { syncState } from "./lib/syncState.svelte";
  import RecordingsModal from "./lib/RecordingsModal.svelte";
  import { deepLink, importSourceFromLink } from "./lib/deepLink.svelte";
  import { IconHost, IconKey, IconSettings, IconTerminal, IconSearch } from "./lib/iconMap";
  import Settings from "./lib/Settings.svelte";
  import WindowControls from "./lib/WindowControls.svelte";
  import { titlebarLift } from "./lib/titlebarLift";
  import { windowChrome } from "./lib/windowChrome.svelte";
  import { Window } from "@wailsio/runtime";
  import QuickPalette from "./lib/QuickPalette.svelte";
  import SnippetPalette from "./lib/SnippetPalette.svelte";
  import ToastHost from "./lib/ToastHost.svelte";
  import TooltipHost from "./lib/TooltipHost.svelte";
  import { toast } from "./lib/toast.svelte.ts";
  import { showConfirm, showConfirmWithCheckbox } from "./lib/confirmModal.svelte.ts";
  import type { PaletteAction } from "./lib/QuickPalette.svelte";
  import { SETTINGS_SECTIONS, EXTERNAL_TABS } from "./lib/settingsSections";
  import { localShellPrefs, type LocalShellKind } from "./lib/localShellPrefs.svelte.ts";
  import { newTabActions } from "./lib/newTabActions.svelte.ts";
  import HostKeyModal from "./lib/HostKeyModal.svelte";
  import AuthPromptModal from "./lib/AuthPromptModal.svelte";
  import OpenAskModal from "./lib/OpenAskModal.svelte";
  import { shellOffers } from "./lib/shellReach.svelte";
  import McpApprovalModal from "./lib/McpApprovalModal.svelte";
  import McpPlanApprovalModal, { type PlanPreview } from "./lib/McpPlanApprovalModal.svelte";
  import McpFactsApprovalModal, { type FactsApprovalRequest } from "./lib/McpFactsApprovalModal.svelte";
  import { savedCommands } from "./lib/savedCommands.svelte";
  import { fleet, fleetOnSelection, type FleetTool } from "./lib/fleetStore.svelte";
  import ShareApprovalModal from "./lib/ShareApprovalModal.svelte";
  import ContextMenu from "./lib/ContextMenu.svelte";
  import FleetModals from "./lib/FleetModals.svelte";
  import ExportConnectionsModal from "./lib/ExportConnectionsModal.svelte";
  import PublishModal from "./lib/PublishModal.svelte";
  import EnrollModal from "./lib/EnrollModal.svelte";
  import { parseSshToolLink } from "./lib/catalogMarks";
  import { publishModal } from "./lib/publishModal.svelte.ts";
  import { exportModal } from "./lib/exportModal.svelte.ts";
  import FolderPicker from "./lib/FolderPicker.svelte";
  import DeleteConfirm from "./lib/DeleteConfirm.svelte";
  import PromptModal from "./lib/PromptModal.svelte";
  import LinkConnectionModal from "./lib/LinkConnectionModal.svelte";
  import ConnectionCheckModal from "./lib/ConnectionCheckModal.svelte";
  import { connectionCheck } from "./lib/connectionCheck.svelte";
  import LoginModal from "./lib/LoginModal.svelte";
  import QuickConnectModal from "./lib/QuickConnectModal.svelte";
  import ConfirmModal from "./lib/ConfirmModal.svelte";
  import CatalogBindModal from "./lib/CatalogBindModal.svelte";
  import CatalogLocalModal from "./lib/CatalogLocalModal.svelte";
  import PresenceTakeoverModal from "./lib/PresenceTakeoverModal.svelte";
  import { connectionActions } from "./lib/connectionActions.svelte";
  import { tunnels } from "./lib/tunnels.svelte.ts";
  import DetachedWindow from "./lib/DetachedWindow.svelte";
  import LogTailWindow from "./lib/LogTailWindow.svelte";
  import ResizeHandle from "./lib/ResizeHandle.svelte";
  import { layoutPrefs } from "./lib/layoutPrefs.svelte";
  import { appPrefs } from "./lib/appPrefs.svelte";
  import { updateCheck } from "./lib/updateCheck.svelte";
  import { desktopAlerts } from "./lib/desktopAlerts.svelte";
  import { refusedText } from "./lib/refusedLogin";
  import { sshHostModal } from "./lib/sshHostModal.svelte.ts";
  import SshConfigHostModal from "./lib/SshConfigHostModal.svelte";
  import { dynEditor } from "./lib/dynEditor.svelte";
  import DynamicFolderEditor from "./lib/DynamicFolderEditor.svelte";
  import { vaultPrefs } from "./lib/vaultPrefs.svelte";
  import { lastSession } from "./lib/lastSession.svelte";
  import StatusBar from "./lib/StatusBar.svelte";
  import { endSession, kafkaPaletteActions, kafkaTabs } from "./lib/kafkaState.svelte";
  import { dbTabs, dbTabTitle } from "./lib/dbState.svelte";

  // Arriving at the terminal view puts the cursor in it, whichever route
  // got here: the toolbar button, a keyboard shortcut, closing Settings,
  // or a connection that switched the view itself. Doing it here rather
  // than at each caller means a new route cannot forget to.
  //
  // Reads view.tab and nothing else, so it runs on entering the view, not
  // on every change within it. focusActivePane is a no-op when a dialog
  // holds the keyboard, so this cannot steal from a modal.
  let wasTerminal = false;
  $effect(() => {
    const isTerminal = view.tab === "terminal";
    if (isTerminal && !wasTerminal) focusActivePane();
    wasTerminal = isTerminal;
  });

  // Load UI preferences early so density / base font size apply
  // before any tree row renders - avoids the brief "compact then
  // jump to cozy" reflow on app start.
  appPrefs.load();
  windowChrome.load();
  vaultPrefs.load();
  localShellPrefs.load();
  lastSession.load();

  let showCreate = $state(false);
  // Folder context for the upcoming credential create - set when the
  // user triggers "+ Credential" from inside a folder header. Reset
  // after the modal opens so the next time + button at the top of
  // the list opens with no preselected folder.
  let createTargetFolderId = $state<string | null>(null);
  let vaultReady = $state(false);
  // When the user (or the idle timer) locks the vault, we want the next
  // VaultGate to demand the passphrase - not silently auto-unlock through
  // the sidecar. Set on lock, cleared on a real unlock.
  let suppressAutoUnlock = $state(false);
  let showPalette = $state(false);
  let showSnippetPalette = $state(false);
  let showShortcuts = $state(false);
  // Pending LLM provisioning-plan approval (mcp_plan_approval_request). Only
  // one is in flight at a time (commit_plan blocks until answered).
  let planApprovals = $state<PlanPreview[]>([]);
  const planApproval = $derived(planApprovals[0] ?? null);
  // Pending LLM gather_facts approval (mcp_facts_approval_request).
  let factsApprovals = $state<FactsApprovalRequest[]>([]);
  const factsApproval = $derived(factsApprovals[0] ?? null);

  // Detached-window mode: the backend opens new top-level windows with
  // URL like "/?detached=<tabId>". When that param exists we render a
  // minimal layout (just TerminalArea + a Redock button) instead of
  // the full main-window UI.
  // Read routing params from the query string, falling back to the hash. Some
  // WebView2 builds drop the query on the initial navigation but keep the
  // hash, so windows opened with /?tcpdump=... or /#tcpdump=... both work.
  function routeParams(): URLSearchParams {
    if (typeof window === "undefined") return new URLSearchParams();
    const q = new URLSearchParams(window.location.search);
    if ([...q.keys()].length > 0) return q;
    const h = window.location.hash.replace(/^#\/?/, "").replace(/^\?/, "");
    return new URLSearchParams(h);
  }
  const urlParams = routeParams();
  const detachedTab = urlParams.get("detached");
  const isDetached = detachedTab !== null;
  // Standalone log-tail window: /?logtail=<sessionId>.
  const logtailSession = urlParams.get("logtail");
  const isLogtailWindow = logtailSession !== null;
  // The window name is derived from the tabId in the backend
  // (WindowDetachTab) so detached windows can reference themselves
  // when closing on redock.
  const detachedWindowName = detachedTab ? `detached-${detachedTab}` : "";

  // Global Ctrl+K / Cmd+K toggles the quick palette. Captured at window
  // level so it works regardless of which view is focused.
  //
  // Tab-navigation shortcuts (Ctrl+Tab / Ctrl+Shift+Tab / Ctrl+1..9 /
  // Ctrl+Shift+W / Ctrl+Shift+T) only fire when we're already in the
  // terminal view - otherwise they'd hijack key combos in Settings /
  // Connections (e.g. Ctrl+1 picking a sidebar item). Ctrl+W / Ctrl+T
  // unshifted are reserved for the shell (readline delete-word /
  // transpose-chars) so we never grab those.
  function cycleTabs(dir: 1 | -1) {
    paneTabs.cycleActive(dir);
    focusActivePane();
  }
  // On Linux (GTK4) Ctrl+Tab never reaches the page: GTK would use it to
  // move keyboard focus off the WebView, so the backend takes it first and
  // sends it here instead (tabkey_linux.go).
  EventsOn("tab_cycle_key", (dir: any) => {
    if (!vaultReady || view.tab !== "terminal") return;
    cycleTabs(Number(dir) < 0 ? -1 : 1);
  });

  // Tabs arriving in the main window (tabTransfer.ts). Here, not in
  // TerminalArea: that unmounts while the main window has no tabs, and an
  // empty main window is a common target. A tab dragged out of a detached
  // window redocks wherever it lands; TerminalArea's tab bar also takes it
  // (and stops it there). Own tab and workspace drags set drag.tabId or
  // carry another type.
  const isMainWindow = !isDetached && !isLogtailWindow;
  function isForeignTabDrag(e: DragEvent): boolean {
    return isMainWindow && !drag.tabId && !!e.dataTransfer?.types.includes(TAB_DRAG_TYPE);
  }
  function onWindowDragOver(e: DragEvent) {
    if (!isForeignTabDrag(e)) return;
    e.preventDefault();
    if (e.dataTransfer) e.dataTransfer.dropEffect = "move";
  }
  function onWindowDrop(e: DragEvent) {
    if (!isForeignTabDrag(e)) return;
    e.preventDefault();
    void acceptTabDrag();
  }
  if (isMainWindow) EventsOn("window_receive_tab", async (data: any) => {
    if ((data?.target ?? "") !== "main") return;
    try {
      const p = await api.windowAcceptTabDrag();
      if (p) await reconstructTabFromPayload(p);
    } catch { /* nothing pending */ }
  });

  function onGlobalKey(e: KeyboardEvent) {
    if (!vaultReady) return;
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k") {
      e.preventDefault();
      showPalette = !showPalette;
      return;
    }
    // Ctrl+Shift+P opens the snippet palette. The palette renders
    // its own "no active session" empty state when there are no
    // terminal tabs, so we don't gate on session count anymore -
    // the user should at least see the palette open instead of
    // wondering whether the shortcut is wired.
    if ((e.ctrlKey || e.metaKey) && e.shiftKey && e.key.toLowerCase() === "p") {
      e.preventDefault();
      showSnippetPalette = !showSnippetPalette;
      return;
    }

    const ctrl = e.ctrlKey || e.metaKey;
    if (!ctrl) return;

    // Ctrl+Tab / Ctrl+Shift+Tab - cycle through terminal tabs with
    // wrap-around. Fires only when the terminal view is showing; in
    // Connections / Settings the combo does nothing so we don't
    // surprise the user mid-form.
    if (e.key === "Tab") {
      if (view.tab !== "terminal") return;
      e.preventDefault();
      cycleTabs(e.shiftKey ? -1 : 1);
      return;
    }

    // Ctrl+1..8 - jump to tab N. Ctrl+9 - jump to last tab
    // (Chrome / VS Code parity).
    if (!e.shiftKey && !e.altKey && /^[1-9]$/.test(e.key)) {
      if (view.tab !== "terminal") return;
      const n = Number(e.key);
      const ok = n === 9
        ? paneTabs.activateIndex(paneTabs.visibleTabs.length - 1)
        : paneTabs.activateIndex(n - 1);
      if (ok) {
        e.preventDefault();
        focusActivePane();
      }
      return;
    }

    // Ctrl+Shift+W - close the active terminal tab. Shifted variant
    // chosen over plain Ctrl+W so we don't fight readline's
    // delete-word in the embedded shell.
    if (e.shiftKey && e.key.toLowerCase() === "w") {
      if (view.tab !== "terminal") return;
      const id = paneTabs.activeTabId;
      if (!id) return;
      e.preventDefault();
      closeActiveTabFromShortcut(id);
      return;
    }

    // Ctrl+Shift+T - reopen the most recently closed tab. Pulls one
    // entry off the closed-tabs stack and sshConnect's each
    // connection it carried; local shells aren't reopenable so they
    // were skipped at close time.
    if (e.shiftKey && e.key.toLowerCase() === "t") {
      e.preventDefault();
      reopenLastClosedTab();
      return;
    }
  }

  // closeActiveTabFromShortcut is the Ctrl+Shift+W path. We don't
  // import TerminalArea's closeTab directly (it's component-local),
  // so we inline the same disconnect-then-remove sequence here. The
  // tab is already pushed to closedTabs via the same path TerminalArea
  // uses when it tears it down - except here we have to do it
  // ourselves before removing.
  async function closeActiveTabFromShortcut(tabId: string) {
    const tab = paneTabs.tabs.find((t) => t.tabId === tabId);
    if (!tab) return;
    const root = tab.root;
    const sessionIds = new Set<string>();
    function collect(node: typeof root) {
      if (node.kind === "pane") sessionIds.add(node.sessionId);
      else { collect(node.a); collect(node.b); }
    }
    collect(root);
    const reopenIds: string[] = [];
    const reopenTs: string[] = [];
    for (const sid of sessionIds) {
      const s = sessions.tabs.find((x) => x.sessionId === sid);
      if (s && s.kind !== "local" && s.kind !== "kafka" && s.kind !== "db" && s.connectionId) {
        reopenIds.push(s.connectionId);
        reopenTs.push(s.terminalSessionId ?? "");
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
    for (const sid of sessionIds) sessions.startClosing(sid);
    for (const sid of sessionIds) {
      const s = sessions.tabs.find((x) => x.sessionId === sid);
      try {
        await endSession(sid, s?.kind);
      } catch {}
      sessions.remove(sid);
    }
    paneTabs.removeTab(tabId);
    if (paneTabs.tabs.length === 0) view.setTab("connections");
  }

  async function reopenLastClosedTab() {
    const entry = closedTabs.pop();
    if (!entry) return;
    if (!(await askOpen(entry.connectionIds))) { closedTabs.push(entry); return; }
    let firstSession: string | null = null;
    for (const [i, connId] of entry.connectionIds.entries()) {
      const c = tree.connectionById(connId);
      if (!c) continue;
      try {
        // A session row reopens as itself; one removed meanwhile
        // reopens as a plain shell.
        const tsId = entry.terminalSessionIds?.[i] ?? "";
        const row = tsId ? await terminalSessionRow(connId, tsId) : null;
        const untrack = connectionActions.trackConnect(connId);
        const r = await (row ? api.sshConnectTerminalSession(row.id) : api.sshConnect(connId)).finally(untrack);
        const name = row ? `${c.name} - ${row.name}` : c.name;
        sessions.add({
          sessionId: r.session_id,
          connectionId: connId,
          name,
          hostname: c.hostname,
          terminalSessionId: row?.id,
          status: "connected",
        });
        if (!firstSession) {
          firstSession = r.session_id;
          const t = paneTabs.addTab(r.session_id, tsId && !row ? c.name : (entry.title || name));
          if (entry.groupName) paneTabs.setGroup(t.tabId, entry.groupName, entry.groupColor);
        } else {
          paneTabs.addTab(r.session_id, name);
        }
      } catch (e) {
        console.error("reopen connect failed", connId, e);
      }
    }
    if (firstSession) view.setTab("terminal");
  }

  // window_redock fires from a detached window when the user clicks
  // "Re-dock". The backend session pool is shared, so we just refresh
  // our session list - any session living in that detached tab
  // already exists here too (via sshActiveSessions); the redock signal
  // is mostly cosmetic for now but the hook is wired for future
  // session-routing finesse.
  // A detached window has no tree and no Settings: what it reveals or
  // opens comes here (RevealInMainWindow), with the main window raised.
  if (!isDetached) {
    EventsOn<{ kind: string; id: string }>("reveal_in_tree", ({ kind, id }) => {
      if (kind === "settings") view.setTabSettingsSection(id);
      else if (kind === "network-profile") view.openNetworkProfile(id);
      else if (kind === "folder" || kind === "connection") view.reveal(kind, id);
    });
  }

  if (!isDetached) {
    EventsOn<{ tabId: string; sessions: string; layout: string }>("window_redock", async ({ sessions: sids, layout: layoutBlob }) => {
      const sessionIds = sids ? sids.split(",") : [];
      if (sessionIds.length === 0) return;
      const wanted = new Set(sessionIds);
      // A redock can carry MULTIPLE tabs (the whole detached window). Decode
      // them all so none are lost.
      const layouts = decodePaneLayoutsMulti(layoutBlob ?? "");
      try {
        // Hydrate SessionStore for every session referenced by the
        // redock. Layout restore (below) maps tree leaves onto these.
        const live = (await api.sshActiveSessions()) ?? [];
        for (const s of live) {
          if (!wanted.has(s.session_id)) continue;
          if (!sessions.tabs.find((t) => t.sessionId === s.session_id)) {
            sessions.add({
              sessionId: s.session_id,
              connectionId: s.connection_id,
              name: s.name,
              hostname: s.hostname,
              terminalSessionId: s.terminal_session_id,
              status: "connected",
            });
          }
        }
        // Local PTY side - without this, redocking a tab that
        // carried a local terminal showed nothing in the main
        // window: the session pool still has the PTY but the
        // store was never told about it.
        const locals = (await api.localShellList()) ?? [];
        for (const l of locals) {
          if (!wanted.has(l.session_id)) continue;
          if (!sessions.tabs.find((t) => t.sessionId === l.session_id)) {
            sessions.add({
              sessionId: l.session_id,
              connectionId: l.connection_id || "local:" + l.session_id,
              name: l.name || l.display || l.kind,
              hostname: l.kind,
              status: "connected",
              kind: "local",
            });
          }
        }
        // Restore the pane tree from the serialized layout so splits
        // and group metadata come back intact. Fall back to one tab
        // per session when the detached window predates the layout
        // payload (defensive - both sides ship in the same release).
        if (layouts.length > 0) {
          for (const lay of layouts) paneTabs.addTabFromLayout(lay);
        } else {
          for (const s of live) {
            if (!wanted.has(s.session_id)) continue;
            paneTabs.addTab(s.session_id, s.name);
          }
          for (const l of locals) {
            if (!wanted.has(l.session_id)) continue;
            paneTabs.addTab(l.session_id, l.name || l.display || l.kind);
          }
        }
        view.setTab("terminal");
      } catch (e) {
        console.error("redock restore failed", e);
      }
    });
  }

  // Warn before quit if the user closes the window with active SSH
  // sessions. Backend cancels the close and emits "quit_request"; we
  // surface a modal and call ConfirmQuit() if the user accepts.
  let quitPromptCount = $state<number | null>(null);
  // Tunnels have no tab, so say how many of the sessions the count holds
  // are tunnels - otherwise one open tab can read as "4 sessions".
  const quitTunnels = $derived(tunnels.list.filter((t) => t.session_id).length);
  // Tray menu actions that need the frontend's flow: a favorite opens
  // like a double-click in the tree, Lock vault locks like the status
  // bar (forgetting the auto-unlock sidecar) so the unlock gate follows.
  EventsOn("tray_connect", (id: any) => {
    if (typeof id === "string" && id) void connectionActions.connectDefault(id);
  });
  EventsOn("tray_lock_vault", async () => {
    try {
      const warning = await api.vaultLock(true);
      window.dispatchEvent(new CustomEvent("vault-lock-now"));
      if (warning) toast.err(warning);
      else toast.ok("Vault locked");
    } catch (e) { console.error("tray lock failed", e); }
  });

  EventsOn("quit_request", (count: any) => {
    quitPromptCount = typeof count === "number" ? count : Number(count ?? 0);
    api.requestAttention().catch(() => {});
  });

  async function confirmQuitAccept() {
    quitPromptCount = null;
    api.clearAttention().catch(() => {});
    try { await api.confirmQuit(); } catch (e) { console.error("confirm quit failed", e); }
  }

  let termMenuOpen = $state(false);

  // Per-platform list of in-app local shells the dropdown offers.
  // The bare "Local shell" button uses "" / auto which picks a
  // sensible default ($SHELL / wsl / powershell) on the backend.
  const platform = (typeof navigator !== "undefined"
    ? navigator.userAgent.toLowerCase()
    : "");
  const isWin = platform.includes("windows");
  const isMac = platform.includes("mac");

  // On a narrow/mobile screen the two-pane split (tree | detail) doesn't
  // fit, so it collapses to single-pane: the tree by default, sliding to
  // the detail pane once the user selects a connection or folder. The
  // detail pane shows a Back affordance to return. Desktop ignores this
  // (both panes always visible).
  const mobileShowDetail = $derived(
    isMobile &&
      (selection.selectedConnection() !== null ||
        selection.selectedFolder() !== null ||
        selection.current.kind === "dynamicEntry"),
  );
  const mobileShowCredDetail = $derived(
    isMobile && (selection.selectedCredential() !== null || selection.selectedCredentialFolder() !== null),
  );
  function mobileBack() {
    selection.select({ kind: "none" });
  }

  // System-back (Android) routing. A back step is meaningful when a mobile
  // detail pane is open, or when we're on a secondary tab (terminal /
  // settings / credentials) rather than the connections list. goBack()
  // reverses one such step; at the root there's nothing to reverse and the
  // OS back exits the app.
  const mobileCanGoBack = $derived(
    isMobile && (mobileShowDetail || mobileShowCredDetail || view.tab !== "connections"),
  );
  function mobileGoBack() {
    if (mobileShowDetail || mobileShowCredDetail) {
      mobileBack();
    } else if (view.tab !== "connections") {
      view.setTab("connections");
    }
  }
  // Keep the app window on the app. A top-level navigation swaps the whole
  // UI for a remote page with no way back - an OAuth login link that failed
  // to reach the real browser did exactly that. External URLs go to the
  // system browser instead. See navigationGuard.ts.
  $effect(() => installNavigationGuard((url) => api.openURL(url)));
  // A middle click on chrome (closing a tab) must never paste into the
  // terminal that grabs focus mid-click. See middleClickGuard.ts.
  $effect(() => installMiddleClickGuard());

  let mobileBackTick: (() => void) | null = null;
  $effect(() => {
    if (!isMobile) return;
    const nav = installMobileBackNav({
      canGoBack: () => mobileCanGoBack,
      goBack: mobileGoBack,
    });
    mobileBackTick = nav.tick;
    nav.tick();
    return () => {
      mobileBackTick = null;
      nav.dispose();
    };
  });
  // Re-arm a synthetic history entry whenever a back step becomes available.
  $effect(() => {
    void mobileCanGoBack;
    mobileBackTick?.();
  });
  // Single source of truth for "the terminal view has nothing to show".
  // When the last tab closes, the {#if paneTabs.tabs.length > 0} guard
  // unmounts TerminalArea; if view.tab were left on "terminal" the body
  // would render blank (a white screen). Several close paths call
  // view.setTab("connections") imperatively, but they are easy to miss
  // (e.g. the tab-bar X vs Ctrl+D took different code paths), so make the
  // bounce reactive here: no live terminal tabs => never sit on the
  // terminal view. Cheap and closes the hole regardless of which path ran.
  $effect(() => {
    if (paneTabs.tabs.length === 0 && view.tab === "terminal") {
      view.setTab("connections");
    }
  });
  const localShellOptions: { kind: string; label: string; short: string }[] = isWin
    ? [
        { kind: "wsl",        label: "WSL (default distro)", short: "WSL" },
        { kind: "powershell", label: "PowerShell",            short: "PowerShell" },
        { kind: "cmd",        label: "Command Prompt",        short: "cmd" },
      ]
    : isMac
      ? [
          { kind: "zsh",  label: "zsh",  short: "zsh" },
          { kind: "bash", label: "bash", short: "bash" },
        ]
      : [
          { kind: "bash", label: "bash", short: "bash" },
          { kind: "zsh",  label: "zsh",  short: "zsh"  },
          { kind: "sh",   label: "sh",   short: "sh"   },
        ];

  // Short label shown on the bare "Local shell" button so the user
  // sees which kind a plain click will open. Falls back to a generic
  // word when no preference is set yet.
  const localShellButtonLabel = $derived.by(() => {
    const k = localShellPrefs.kind;
    if (!k) return "Local shell";
    const opt = localShellOptions.find((o) => o.kind === k);
    return opt ? `Local: ${opt.short}` : "Local shell";
  });

  // Resolve the kind to actually spawn. Explicit `kind` argument
  // wins (dropdown click), then the saved preference, then "" so the
  // backend picks an auto fallback.
  async function openLocalShell(kind?: string, dir?: string) {
    const effective = kind ?? localShellPrefs.kind ?? "";
    try {
      const res = await api.localShellOpen(effective, dir ?? "", 120, 32);
      sessions.add({
        sessionId: res.session_id,
        connectionId: "",
        name: res.display,
        hostname: res.kind,
        kind: "local",
        status: "connected",
      });
      paneTabs.addTab(res.session_id, res.display);
      view.setTab("terminal");
      if (await api.shellSshOffer().catch(() => false)) shellOffers[res.session_id] = true;
    } catch (e: any) {
      toast.err(`Failed to open local shell: ${e?.message ?? String(e)}`);
    }
  }

  // Hand the tab strip's "+" the two things it offers. Both live here -
  // the palette is local state, openLocalShell closes over prefs and the
  // session store - while the button itself renders in TerminalArea,
  // which takes no props.
  $effect(() => {
    // Name what will actually open ("PowerShell", "bash") rather than a
    // generic word, so the menu entry matches the user's preference.
    newTabActions.localShellLabel = localShellButtonLabel.replace(/^Local: /, "");
  });
  $effect(() => {
    newTabActions.register({
      openPalette: () => { showPalette = true; },
      openLocalShell: (kind?: string) => { void openLocalShell(kind); },
    });
    return () => newTabActions.unregister();
  });

  // App commands for the quick palette (">" prefix or fuzzy match).
  // Workspace-open rows are built inside the palette itself.
  const FLEET_ACTIONS: [FleetTool, string, ...string[]][] = [
    ["run", "Run command", "batch", "exec"],
    ["compare", "Compare file", "diff", "config"],
    ["logins", "Check all logins", "password", "credential", "key"],
    ["facts", "Gather facts", "inventory", "report"],
    ["tls", "Check TLS certificates", "ssl", "expiry"],
    ["download", "Download files", "sftp", "scp", "copy"],
    ["upload", "Upload file", "sftp", "scp", "copy"],
    ["copykey", "Copy SSH key", "authorized_keys", "ssh-copy-id"],
  ];

  const paletteActions: PaletteAction[] = [
    {
      id: "open-settings",
      title: "Open Settings",
      hint: "open",
      keywords: ["settings", "preferences", "config", "options"],
      run: () => view.setTab("settings"),
    },
    {
      id: "new-local-shell",
      title: "New local shell tab",
      hint: "open",
      keywords: ["shell", "terminal", "local", "cmd", "powershell", "bash"],
      run: () => openLocalShell(),
    },
    // On what is selected in the tree: without these a search for "compare"
    // found nothing, though the tool is in the menus.
    ...FLEET_ACTIONS.map(([tool, title, ...keywords]): PaletteAction => ({
      id: "fleet:" + tool,
      title: `${title}…`,
      hint: "open",
      keywords: ["fleet", ...keywords],
      run: () => fleetOnSelection(tool, title),
    })),
    {
      id: "close-all-tabs",
      title: "Close all tabs…",
      hint: "close",
      keywords: ["tabs", "disconnect", "close"],
      run: () => (newTabActions.closeAll ? newTabActions.closeAll() : toast.info("No tabs are open")),
    },
    {
      id: "lock-vault",
      title: "Lock vault",
      hint: "lock",
      keywords: ["vault", "lock", "security", "passphrase"],
      run: async () => {
        const ok = await showConfirm({
          title: "Lock vault",
          message: "Lock the vault now? You'll be prompted to unlock on the next vault-backed action.",
          okLabel: "Lock",
        });
        if (!ok) return;
        // Forget the sidecar so the next launch prompts too - same
        // semantics as the status-bar lock.
        const warning = await api.vaultLock(true);
        window.dispatchEvent(new CustomEvent("vault-lock-now"));
        if (warning) toast.err(warning);
        else toast.ok("Vault locked");
      },
    },
    {
      id: "toggle-recording",
      title: "Record / stop recording session",
      hint: "record",
      keywords: ["record", "recording", "cast", "asciinema", "capture", "session"],
      run: async () => {
        const tabId = paneTabs.activeTabId;
        const sid = tabId ? paneTabs.activePane(tabId)?.sessionId : null;
        if (!sid) {
          toast.err("No active terminal session");
          return;
        }
        await recording.toggle(sid);
      },
    },
    {
      id: "open-recordings",
      title: "Browse session recordings",
      hint: "open",
      keywords: ["recordings", "cast", "playback", "replay", "asciinema", "player"],
      run: () => recordingsModal.open(),
    },
    {
      id: "check-updates",
      title: "Check for updates",
      hint: "run",
      keywords: ["update", "upgrade", "version", "release"],
      run: async () => {
        await updateCheck.run();
        if (updateCheck.available) {
          toast.ok(`Update available: ${updateCheck.latest}`);
        } else if (updateCheck.lastError) {
          toast.err(`Update check failed: ${updateCheck.lastError}`);
        } else {
          toast.ok(`Up to date (${updateCheck.current})`);
        }
      },
    },
    // One "Settings: X" jump per Settings section, so Ctrl-K "bitwarden"
    // (or "wireguard", "2fa"...) lands directly on the right pane
    // instead of the palette only knowing about connections. Keywords
    // come from the shared section list; title + group are always
    // searchable.
    ...SETTINGS_SECTIONS.map((s): PaletteAction => ({
      id: "settings:" + s.id,
      title: `Settings: ${s.title}`,
      hint: "open",
      keywords: ["settings", s.title, s.group, ...(s.keywords ?? [])],
      run: () => view.setTabSettingsSection(s.id),
    })),
    // The three external secret managers live behind one "External
    // secrets" section but each is still directly findable - the id
    // deep-links to its tab (Settings.setTabSettingsSection routes
    // keepass/bitwarden/infisical to the section + tab).
    ...EXTERNAL_TABS.map((t): PaletteAction => ({
      id: "settings:external:" + t.id,
      title: `Settings: ${t.title}`,
      hint: "open",
      keywords: ["settings", "external secrets", t.title, ...t.keywords],
      run: () => view.setTabSettingsSection(t.id),
    })),
  ];

  const savedCommandActions = () => savedCommands.list.map((s): PaletteAction => ({
    id: "saved-command:" + s.id,
    title: `Run ${s.name} on ${savedCommands.where(s)}`,
    hint: "run",
    keywords: ["saved command", s.name, ...(s.tags ?? [])],
    run: () => savedCommands.open(s, true),
  }));

  async function openNativeTerminal() {
    let kind = "windowsterminal";
    try {
      const saved = await api.settingsGet("external_terminal_kind");
      if (saved) kind = saved;
    } catch { /* default */ }
    try {
      await api.openNativeTerminal(kind);
    } catch (e: any) {
      toast.err(`Open native terminal failed: ${e?.message ?? String(e)}`);
    }
  }
  function confirmQuitCancel() {
    quitPromptCount = null;
    api.clearAttention().catch(() => {});
  }

  // Dynamic-inventory folder refresh notification - reload entries
  // for the affected folder so the tree picks up new VMs / status
  // changes without a global tree.load().
  EventsOn("dynamic_folder_refreshed", async (folderId: any) => {
    if (typeof folderId === "string" && folderId) {
      await tree.loadDynamicEntries(folderId);
      // Rows under its hosts are drawn by entry id: a host that just
      // appeared (or was pinned away) changes which rows show.
      await treeSessions.refresh();
      // The same for the bookmarks pinned under them.
      await treeBookmarks.refresh();
    }
  });

  // Deep link from ssh-tool-catalog: `ssh-tool://import?source=URL`
  // arrived as a CLI arg. Land in Settings → Import (archive source)
  // with the URL pre-fetched.
  EventsOn("deep_link_import", (url: any) => {
    if (typeof url !== "string" || !url) return;
    // A catalog enrollment link (Android hands over the whole URL).
    const link = parseSshToolLink(url);
    if (link?.kind === "catalog") {
      catalogs.startEnroll(link.url, link.code);
      return;
    }
    if (link?.kind === "catalog_open") {
      void openCatalogLink({ url: link.url, kind: link.recordKind, uuid: link.uuid });
      return;
    }
    const source = importSourceFromLink(url);
    if (!source) return;
    deepLink.setImportURL(source);
    view.setTab("settings");
  });
  // ssh-tool://catalog/add from the catalog's web page: a confirmation,
  // never a redemption on its own.
  EventsOn("deep_link_catalog", (l: any) => {
    if (l && typeof l.url === "string" && typeof l.code === "string") catalogs.startEnroll(l.url, l.code);
  });
  // ssh-tool://catalog/open: select and reveal a catalog record, nothing
  // more (catalogOpenLink.ts).
  EventsOn("deep_link_catalog_open", (l: any) => {
    if (l && typeof l.url === "string" && typeof l.kind === "string" && typeof l.uuid === "string") void openCatalogLink(l);
  });

  // OS file-manager integration: "Open in ssh-tool" on a directory
  // launches/reuses the app with --open-dir; the backend forwards the
  // path here and we open the default local shell cd'd into it.
  EventsOn("open_dir_shell", (dir: any) => {
    if (typeof dir === "string" && dir) {
      openLocalShell(undefined, dir);
    }
  });

  // Auto-sync notifications: another machine pushed a newer profile
  // (periodic remote check or a refused auto-push). Pull is manual -
  // clicking the toast jumps to Settings > Sync, and the status-bar
  // pill (syncState) stays lit in case the toast is missed.
  syncState.init((info) => {
    const dev = info.device ? ` from ${info.device}` : "";
    toast.info(
      `Sync: newer profile available${dev} - click to pull`,
      10000,
      () => syncState.quickPull(),
    );
  });
  EventsOn("sync_auto_pushed", (gen: any) => {
    toast.info(`Synced (generation ${gen})`, 2000);
  });
  // Tunnels started without a click (auto-start, reconnect restore) report
  // a failed start here, and any start reports an auto port that moved.
  EventsOn("forward_notice", (n: any) => {
    if (n?.level === "err") toast.err(n.message, 8000);
    else if (n?.message) toast.info(n.message, 6000);
  });
  // An auto-mode connect went directly because the profile's plugin is
  // not installed (once per profile per run); click opens the profile,
  // which offers the download.
  EventsOn("network_notice", (n: any) => {
    if (!n?.message) return;
    const id = typeof n.profile_id === "string" ? n.profile_id : "";
    toast.push("err", n.message, 12000, id ? () => view.openNetworkProfile(id) : undefined);
  });
  // Live pull applied the other machine's profile into the running DB.
  // Reload every store that reads from it; SSH sessions are untouched.
  if (isMainWindow) catalogs.init();
  EventsOn("profile_reloaded", async () => {
    // Network profiles and workspaces too: their stores load once and
    // otherwise only refresh on their own changes, so what was pulled
    // from another machine stayed hidden until a restart.
    lastChecks.clear(); // a secret may be another one now
    await Promise.all([tree.load(), credentials.load(), networkProfiles.load(true), workspaces.load()]);
    // The inventory hosts in view too: their own settings (disabled, the local
    // shell) come with the profile, and only a refresh reads them otherwise.
    const inventories = new Set(tree.folders.map((f) => f.id));
    await Promise.all(Object.keys(tree.dynamicEntries).filter((id) => inventories.has(id)).map((id) => tree.loadDynamicEntries(id)));
  });

  // Listen for host key challenges emitted by the Go backend during SSH connect.
  EventsOn("host_key_withdrawn", (id: string) => {
    hostKeyStore.queue = hostKeyStore.queue.filter((q) => q.challengeId !== id);
    attentionDone();
  });
  EventsOn("host_key_challenge", (data: any) => {
    api.requestAttention().catch(() => {});
    api.sendPromptNotification(
      "prompt",
      "Host key verification",
      `Confirm the host key for ${data.hostname ?? "a host"} to continue connecting.`,
    ).catch(() => {});
    hostKeyStore.set({
      challengeId: data.challenge_id,
      hostname: data.hostname,
      port: data.port,
      keyType: data.key_type,
      fingerprint: data.fingerprint,
      status: data.status,
      oldFingerprint: data.old_fingerprint,
      keyB64: data.key_b64 ?? "",
    });
  });

  // A login typed at a prompt was saved on a connection: its row (username,
  // password mark) and the errors from before it are out of date.
  EventsOn("connection_login_saved", () => {
    connectionActions.clearConnectErrors();
    void tree.load();
  });

  EventsOn("connection_login_save_failed", (data: any) => {
    toast.err(`Connected, but the login was not saved for ${data?.name ?? "the connection"}: ${data?.error ?? ""}`, 10000);
  });

  // null cancels.
  async function answerAuthPrompt(answers: string[] | null) {
    const p = authPromptStore.pending!;
    authPromptStore.shift();
    if (authPromptStore.queue.length === 0) api.clearAttention().catch(() => {});
    await api.sshRespondAuthPrompt(p.promptId, answers ?? [], answers === null);
  }

  function jumpOf(data: any) {
    return { jumpName: data.jump_name || "", jumpStep: data.jump_step ?? 0, jumpSteps: data.jump_steps ?? 0 };
  }

  // Interactive username prompt (hop has no configured user).
  EventsOn("username_prompt", (data: any) => {
    api.requestAttention().catch(() => {});
    api.sendPromptNotification(
      "prompt",
      "Username required",
      `Enter a username to connect to ${data.host ?? "the server"}.`,
    ).catch(() => {});
    authPromptStore.enqueue({
      promptId: data.prompt_id,
      kind: "username",
      label: data.label ?? "",
      host: data.host ?? "",
      port: data.port ?? 22,
      rememberFor: data.remember_for || undefined,
      rememberOff: !!data.remember_off,
      ...jumpOf(data),
      questions: [{ echo: true, text: "Username" }],
    });
  });

  // A Kafka or Database tab was closed, in whichever window.
  EventsOn("tab_handle_closed", (id: any) => {
    kafkaTabs.forget(id);
    dbTabs.forget(id);
  });

  // Something needs a VPN whose profile says to ask first.
  EventsOn("vpn_prompt", (data: any) => {
    api.requestAttention().catch(() => {});
    api.sendPromptNotification("prompt", `Connect VPN ${data.name}?`, `${data.on_its_own ? "A tab or a program" : data.wanted_by || "A connection"} needs it.`).catch(() => {});
    authPromptStore.enqueue({
      promptId: data.prompt_id, kind: "vpn", label: data.wanted_by ?? "", fromShell: !!data.shell, host: "", port: 0,
      name: data.name ?? "", onItsOwn: !!data.on_its_own, questions: [],
    });
  });

  // A command in a local shell goes to a connection that asks first.
  EventsOn("shell_ssh_prompt", (data: any) => {
    api.requestAttention().catch(() => {});
    api.sendPromptNotification("prompt", `Open ${data.name}?`, "A command in a local shell wants to go there.").catch(() => {});
    authPromptStore.enqueue({
      promptId: data.prompt_id, kind: "shell", label: data.path ?? data.name ?? "", host: "", port: 0,
      name: data.name ?? "", questions: [],
    });
  });
  EventsOn("shell_ssh_failed", (why: string) => {
    toast.err(`This local shell cannot use your connections: ${why}`);
  });

  // A question closed without the user: the taskbar stays lit while another waits.
  function attentionDone() {
    if (mcpApprovalStore.pending || shareApprovalStore.pending || planApprovals.length || factsApprovals.length ||
      authPromptStore.queue.length || hostKeyStore.queue.length || quitPromptCount !== null) return;
    api.clearAttention().catch(() => {});
  }

  // The connect behind a prompt was cancelled or the prompt timed out.
  EventsOn("auth_prompt_gone", (data: any) => {
    if (data?.prompt_id) authPromptStore.remove(data.prompt_id);
    attentionDone();
  });

  // Interactive keyboard-interactive / password prompt (server 2FA or a
  // rejected key falling back to a live password).
  EventsOn("auth_prompt", (data: any) => {
    api.requestAttention().catch(() => {});
    api.sendPromptNotification(
      "prompt",
      "Authentication required",
      data.user
        ? `${data.user}@${data.host ?? "server"} is asking for a password or verification code.`
        : `${data.host ?? "The server"} is asking for a password or verification code.`,
    ).catch(() => {});
    authPromptStore.enqueue({
      promptId: data.prompt_id,
      kind: "auth",
      label: data.label ?? "",
      host: data.host ?? "",
      port: data.port ?? 22,
      user: data.user ?? "",
      name: data.name ?? "",
      instruction: data.instruction ?? "",
      questions: (data.questions ?? []).map((q: any) => ({ echo: !!q.echo, text: q.text ?? "" })),
      saveFor: data.save_for || undefined,
      saveLocked: !!data.save_locked,
      canSwitchUser: !!data.can_switch_user,
      refused: refusedText(data) || undefined,
      ...jumpOf(data),
    });
  });

  // LLM (MCP bridge) command-approval requests.
  EventsOn("mcp_approval_request", (data: any) => {
    api.requestAttention().catch(() => {});
    const verb = data.kind === "connect" ? "open a connection"
      : data.kind === "type" ? "type into the terminal"
      : data.kind === "file" ? "download a file"
      : "run a command";
    api.sendPromptNotification(
      "llm",
      "LLM approval needed",
      `An LLM wants to ${verb} on ${data.session_name ?? "a session"}.`,
    ).catch(() => {});
    mcpApprovalStore.enqueue({
      approvalId: data.approval_id,
      sessionId: data.session_id,
      sessionName: data.session_name,
      kind: data.kind,
      command: data.command,
      explanation: data.explanation || undefined,
      risks: data.risks ?? [],
      sudoPassword: !!data.sudo_password,
      sudoRemember: !!data.sudo_remember,
    });
  });

  // LLM provisioning plan ready for approval: render the whole tree in a modal.
  EventsOn("mcp_plan_approval_request", (data: any) => {
    api.requestAttention().catch(() => {});
    const cn = data?.counts?.connections ?? 0;
    api.sendPromptNotification(
      "llm",
      "LLM wants to create connections",
      `Review ${cn} connection${cn === 1 ? "" : "s"} the LLM prepared before they are added.`,
    ).catch(() => {});
    // Queued: a newer plan waits instead of replacing the one being read.
    planApprovals = [...planApprovals, showHiddenIn(data as PlanPreview)];
  });

  EventsOn("mcp_facts_approval_request", (data: any) => {
    api.requestAttention().catch(() => {});
    const n = data?.hosts?.length ?? 0;
    api.sendPromptNotification(
      "llm",
      "LLM wants to gather facts",
      `Review the ${n} host${n === 1 ? "" : "s"} and the facts before anything connects.`,
    ).catch(() => {});
    factsApprovals = [...factsApprovals, showHiddenIn(data as FactsApprovalRequest)];
  });
  // Nobody waits for an answer any more (timed out, or answered elsewhere).
  EventsOn("approval_closed", (id: any) => {
    mcpApprovalStore.drop(id);
    shareApprovalStore.drop(id);
    planApprovals = planApprovals.filter((p) => p.approval_id !== id);
    factsApprovals = factsApprovals.filter((f) => f.approval_id !== id);
    attentionDone();
  });
  // A run stored outside the dialog (gather_facts over MCP).
  EventsOn("fleet_facts_saved", (data: any) => {
    if (data?.folder_id) fleet.forgetFacts(data.folder_id);
  });

  // Keep the "shared with LLM" tab markers in sync.
  EventsOn("mcp_grants_changed", (data: any) => {
    mcpShared.setFrom((data as { session_id: string }[]) ?? []);
  });
  api.mcpListGrants().then((g) => mcpShared.setFrom(g ?? [])).catch(() => {});

  // Whether the MCP bridge is enabled - gates the robot affordances.
  EventsOn("mcp_bridge_toggled", (on: any) => { mcpBridge.setEnabled(!!on); });
  api.settingsGet("mcp_bridge_enabled").then((v) => mcpBridge.setEnabled(v === "1" || v === "true")).catch(() => {});

  // ----- browser session sharing -----

  // A guest opened a share link and is waiting; the host allows only the
  // prompt whose join code the guest reads out.
  EventsOn("share_approval_request", (data: any) => {
    api.requestAttention().catch(() => {});
    api.sendPromptNotification(
      "sharing",
      "Someone wants to join your shared session",
      `${data.remote_ip ?? "A guest"} is waiting - allow only if they read you the join code.`,
    ).catch(() => {});
    shareApprovalStore.enqueue({
      approvalId: data.approval_id,
      shareId: data.share_id,
      remoteIp: data.remote_ip,
      joinCode: data.join_code ?? "",
      fingerprint: data.fingerprint,
      level: data.level,
      tabs: data.tabs ?? [],
    });
  });

  // Active shares changed (start / attach / detach / stop) - refresh the badges.
  EventsOn("share_changed", (data: any) => {
    shareShared.setFrom((data as any[]) ?? []);
  });

  // A guest switched to a different tab than the host - show where they are.
  EventsOn("share_guest_tab", (data: any) => {
    if (data?.share_id !== undefined && data?.index !== undefined) {
      shareShared.guestViewingTab(data.share_id, data.index);
    }
  });

  // Whether sharing is enabled - gates the share affordances.
  EventsOn("share_toggled", (on: any) => { shareBridge.setEnabled(!!on); });
  api.settingsGet("share_enabled").then((v) => shareBridge.setEnabled(v === "1" || v === "true")).catch(() => {});

  // The LLM opened a session via the MCP bridge's connect tool. The backend
  // holds the live session but no tab exists (the frontend normally creates
  // it after its own connect). Add the tab + switch to it so the user sees it.
  EventsOn("mcp_session_opened", (data: any) => {
    if (isDetached) return; // only the main window owns tab creation here
    const sid = data.session_id as string;
    if (!sid || sessions.tabs.find((s) => s.sessionId === sid)) return;
    sessions.add({
      sessionId: sid,
      connectionId: data.connection_id ?? "",
      name: data.name ?? "",
      hostname: data.hostname ?? "",
      status: "connected",
    });
    paneTabs.addTab(sid, data.name ?? "session");
    view.setTab("terminal");
  });

  // Same for a Kafka tab the LLM opened with open_kafka.
  // A detached window was closed with its X: the backend ended its
  // sessions. Drop the ones this window still lists without showing them
  // (a Kafka handle sends no state event; its entry kept the connection
  // green and the tab count one too high).
  EventsOn("detached_sessions_closed", (ids: string[] | null) => {
    for (const sid of ids ?? []) {
      if (paneTabs.countLeavesForSession(sid) > 0) continue;
      kafkaTabs.forget(sid);
      dbTabs.forget(sid);
      sessions.remove(sid);
    }
  });
  // A Database tab the LLM opened with open_db.
  EventsOn("mcp_db_opened", (info: any) => {
    if (isDetached) return;
    if (!info?.id || sessions.tabs.find((s) => s.sessionId === info.id)) return;
    const conn = tree.connectionById(info.connection_id);
    connectionActions.addDbSession(info, conn?.hostname ?? "");
    paneTabs.addDbTab(info.id, dbTabTitle(info));
    view.setTab("terminal");
  });
  EventsOn("mcp_kafka_opened", (info: any) => {
    if (isDetached) return;
    if (!info?.id || sessions.tabs.find((s) => s.sessionId === info.id)) return;
    const conn = tree.connectionById(info.connection_id);
    connectionActions.addKafkaSession(info, conn?.hostname ?? "");
    paneTabs.addKafkaTab(info.id, `${info.name} (Kafka)`);
    view.setTab("terminal");
  });

  // Load saved layout once at boot so the sidebar comes up at the
  // last-used width instead of the 320 default.
  layoutPrefs.load();

  // Update check: 5 s after boot (let the UI settle) then every
  // 6 h. Honours the update_check_disabled setting on the backend
  // side; if disabled, the IPC fast-returns with Error set and
  // the status bar stays quiet.
  setTimeout(() => { updateCheck.run(); }, 5000);
  setInterval(() => { updateCheck.run(); }, 6 * 60 * 60 * 1000);

  // Offer to finish the install when the binary was just downloaded and
  // run in place (Linux). That works, but there is no menu entry and no
  // icon, which is what makes the app look half-installed. Installing
  // copies it to ~/.local/bin and writes the desktop entry - no root,
  // and the binary stays user-owned so the in-app updater keeps working.
  //
  // Asked at most once: a packaged install reports can_offer false, and
  // a decline is remembered so this never becomes nagging. 8 s so it
  // lands after the update toast rather than competing with it.
  // Someone launched a different copy of ssh-tool while this one is
  // running. The single-instance guard handed us its argv and exited it,
  // which is right for a deep link and wrong for an upgrade: without
  // this the user double-clicks the build they just downloaded, watches
  // the old window come forward, and concludes the download is broken.
  EventsOn("other_build_launched", (b: { version: string; exe_path: string; newer: boolean }) => {
    const what = b.newer ? `A newer build (${b.version})` : `A different build (${b.version})`;
    toast.info(
      `${what} was launched from ${b.exe_path}, but this copy is already running. Quit ssh-tool first, then start the new one.`,
      0,
    );
  });

  // Offer to finish the install when the binary was just downloaded and
  // run in place. That works, but there is no menu entry and no icon,
  // which is what makes the app look half-installed. Installing copies
  // it to a per-user location and registers the launcher entry - no
  // root or admin, and the binary stays user-owned so the in-app updater
  // keeps working.
  //
  // A modal rather than a toast: this decides where the app lives from
  // now on, and a toast in the corner is easy to miss and easy to
  // dismiss by accident. The modal carries its own opt-out, so saying
  // "not now, and stop asking" takes one click instead of a trip to
  // Settings.
  //
  // Raised as soon as the app is usable rather than on a timer. A delay
  // long enough to let the window settle is also long enough for the
  // user to have opened a connection and started typing, and a modal
  // landing mid-command is worse than one that is simply there when the
  // window opens.
  //
  // Gated on vaultReady for the same reason: VaultGate owns the screen
  // until the passphrase is in, and stacking a second dialog over it
  // would be both confusing and easy to dismiss by accident.
  let installOfferAsked = false;

  async function askAboutInstall() {
    try {
      // Persisted opt-out, shared with the Settings toggle. In the
      // database rather than localStorage: clearing the webview's data
      // should not bring a dismissed prompt back.
      if ((await api.settingsGet("install_offer_disabled")) === "1") return;
      // A first start (nothing in the tree yet) is busy enough: the vault
      // was just created and a catalog or an import comes next. The offer
      // waits for a later start; it also no longer sits where the hand
      // still is after "Create vault".
      if (tree.connections.length === 0 && tree.folders.every((f) => !f.catalog_id)) return;
      const st = await api.getInstallState();
      if (!st.can_offer) return;

      const menu = navigator.userAgent.includes("Windows")
        ? "the Start Menu"
        : "your applications menu";
      // Replacing an existing install is a different question from
      // adding an entry, and the upgrade case is where saying nothing
      // costs most: the launcher still opens the old binary, so
      // clicking the icon tomorrow quietly goes back to it.
      const { ok, checked } = await showConfirmWithCheckbox(
        st.replaces
          ? {
              title: "Replace the installed copy?",
              message:
                `${menu} opens ${st.target_path}` +
                (st.installed_version ? ` (${st.installed_version})` : "") +
                `, but you are running ${st.exe_path}. ` +
                "Replacing it means the shortcut starts this version from now on.",
              okLabel: "Replace",
              checkboxLabel: "Don't ask again",
            }
          : {
              title: `Add ssh-tool to ${menu}?`,
              message:
                `ssh-tool is running from ${st.exe_path}, so it has no entry in ${menu}. ` +
                `Installing copies it to ${st.target_path} and creates the shortcut. ` +
                "No administrator rights, and updates keep working from inside the app.",
              okLabel: "Install",
              checkboxLabel: "Don't ask again",
            },
      );

      // The checkbox is honoured either way: ticking it on the way to
      // "no" is the whole point, and ticking it while accepting means
      // "do it, and do not raise this again".
      if (checked) {
        api.settingsSet("install_offer_disabled", "1").catch(console.warn);
      }
      if (!ok) return;

      const path = await api.installToUserPrefix();
      // The running process is still the binary that was launched, so
      // the window stays bound to a path with no desktop entry until it
      // restarts - the icon would still look wrong.
      const restart = await showConfirm({
        title: "Restart now?",
        message:
          `Installed to ${path}. ssh-tool is still running the copy you launched; ` +
          "restarting switches to the installed one.",
        okLabel: "Restart",
        cancelLabel: "Later",
      });
      if (restart) {
        api.relaunchFromInstall(path).catch((e: any) => toast.err(humanError(e), 6000));
      }
    } catch (e: any) {
      // Never block startup on this, but do not swallow a failed
      // install either - the user just asked for it.
      if (e) toast.err(humanError(e), 6000);
    }
  }
  // Subscribe to the backend-owned broadcast set so every window's
  // local mirror stays in sync. Idempotent - safe to call from
  // both the main App and DetachedWindow.
  //
  // Has to go inside $effect (post-mount) rather than top-level
  // script so the Wails runtime is guaranteed initialized. Calling
  // Events.On before window._wails is ready silently registers a
  // listener that nothing dispatches into.
  $effect(() => {
    broadcast.init();
    recording.init();
  });

  // CredFolderNode dispatches this when the user picks "New
  // credential here" from the right-click menu - pre-target the
  // create modal at that folder. Single listener at App scope so
  // CredentialList / CredFolderNode don't have to know about each
  // other.
  $effect(() => {
    const handler = (e: Event) => {
      const fid = (e as CustomEvent<string>).detail;
      createTargetFolderId = fid;
      showCreate = true;
    };
    window.addEventListener("credential-create-in-folder", handler);
    return () => window.removeEventListener("credential-create-in-folder", handler);
  });

  // A pane's snippet-palette button dispatches this (the Ctrl+Shift+P
  // shortcut isn't discoverable, so the toolbar gets an explicit control).
  $effect(() => {
    const handler = () => { if (vaultReady) showSnippetPalette = true; };
    window.addEventListener("open-snippet-palette", handler);
    return () => window.removeEventListener("open-snippet-palette", handler);
  });

  // Vault auto-lock: when the user is idle for vaultPrefs.autoLockMinutes
  // we call VaultLock(false) and flip vaultReady back to false so
  // VaultGate re-prompts. Sessions / port-forwards keep running - only
  // the credential tree gets re-protected, which matches what most
  // password managers do.
  //
  // 0 = disabled. Activity = mousemove, keydown, mousedown, wheel.
  // We reset on any of those; touchstart too for completeness.
  $effect(() => {
    if (!vaultReady) return;
    const minutes = vaultPrefs.autoLockMinutes;
    console.debug("[vault] auto-lock effect", { vaultReady, minutes });
    if (minutes <= 0) return;
    const idleMs = minutes * 60_000;
    let timer: ReturnType<typeof setTimeout> | null = null;
    const reset = () => {
      if (timer) clearTimeout(timer);
      timer = setTimeout(() => {
        console.debug("[vault] idle timeout fired - locking");
        api.vaultLock(false).catch(console.warn);
        suppressAutoUnlock = true;
        vaultReady = false;
        vaultState.markLocked();
      }, idleMs);
    };
    const opts = { capture: true, passive: true } as AddEventListenerOptions;
    window.addEventListener("mousemove", reset, opts);
    window.addEventListener("keydown", reset, opts);
    window.addEventListener("mousedown", reset, opts);
    window.addEventListener("wheel", reset, opts);
    window.addEventListener("touchstart", reset, opts);
    reset(); // arm
    return () => {
      if (timer) clearTimeout(timer);
      window.removeEventListener("mousemove", reset, opts);
      window.removeEventListener("keydown", reset, opts);
      window.removeEventListener("mousedown", reset, opts);
      window.removeEventListener("wheel", reset, opts);
      window.removeEventListener("touchstart", reset, opts);
    };
  });

  // Manual-lock escape hatch from the status bar. Status bar fires
  // the event; we flip vaultReady so VaultGate re-prompts on the
  // next user action.
  $effect(() => {
    function onLock() {
      if (vaultReady) {
        suppressAutoUnlock = true;
        vaultReady = false;
        vaultState.markLocked();
      }
    }
    window.addEventListener("vault-lock-now", onLock);
    return () => window.removeEventListener("vault-lock-now", onLock);
  });

  // Unlock request from the status-bar pill (or the credentials banner).
  // Re-showing VaultGate IS the unlock flow - it owns passphrase entry, the
  // auto-unlock probe and the mobile biometric path.
  //
  // suppressAutoUnlock is deliberately left as it stands. If the vault was
  // locked manually or by the idle timer, that flag is set and the gate must
  // demand the passphrase; clearing it here would let the sidecar silently
  // re-open the vault the user just chose to close.
  $effect(() => {
    function onUnlock() {
      vaultReady = false;
    }
    window.addEventListener("vault-unlock-now", onUnlock);
    return () => window.removeEventListener("vault-unlock-now", onUnlock);
  });

  // Reflect the active connection in the OS window / taskbar title.
  // Wails v3 alpha doesn't propagate document.title to the native title,
  // so we push it through SetWindowTitle. Shows the active tab's title
  // on the terminal view; falls back to the section name elsewhere. A
  // detached window titles itself after its tab, and leaves the main
  // window's title alone.
  $effect(() => {
    const base = "ssh-tool";
    let t = base;
    if (isDetached) {
      const active = paneTabs.activeTitle();
      if (active) t = `${active} - ${base}`;
      document.title = t;
      api.setDetachedWindowTitle(detachedWindowName, t).catch(() => {});
      return;
    }
    if (view.tab === "terminal") {
      const active = paneTabs.activeTitle();
      if (active) t = `${active} - ${base}`;
    } else if (view.tab === "credentials") {
      t = `Credentials - ${base}`;
    } else if (view.tab === "settings") {
      t = `Settings - ${base}`;
    }
    document.title = t; // harmless; some platforms also use it
    api.setWindowTitle(t).catch(() => {});
  });

  // Backend signals "vault locked during connect" when an SSH
  // attempt failed because the credential's secret couldn't be
  // decrypted. Flip vaultReady so VaultGate pops the prompt and
  // toast the user with the connection target so they know which
  // attempt was blocked.
  $effect(() => {
    if (!vaultReady) return;
    const unsub = EventsOn("vault_locked_during_connect", (p: { hostname?: string; message?: string }) => {
      suppressAutoUnlock = true;
      vaultReady = false;
      vaultState.markLocked();
      toast.err(`Vault locked while connecting to ${p?.hostname ?? "host"}. Unlock and retry.`);
    });
    return () => unsub?.();
  });

  async function onVaultReady() {
    suppressAutoUnlock = false;
    vaultReady = true;
    // The gate also returns here via "Skip (memory only)", which leaves the
    // vault LOCKED. Read the backend rather than assuming success, so the
    // status-bar pill reflects a skip instead of claiming unlocked.
    void vaultState.refresh();
    await Promise.all([tree.load(), credentials.load()]);
    // Recover any SSH sessions / forwards that the Go backend kept alive
    // across a UI reload (Ctrl+R, Vite HMR, etc.). The backend goroutines
    // were never killed - only this frontend view of them was lost.
    let recovered = 0;
    try {
      const live = (await api.sshActiveSessions()) ?? [];
      for (const s of live) {
        if (sessions.tabs.find((t) => t.sessionId === s.session_id)) continue;
        sessions.add({
          sessionId: s.session_id,
          connectionId: s.connection_id,
          name: s.name,
          hostname: s.hostname,
          terminalSessionId: s.terminal_session_id,
          status: "connected",
        });
        paneTabs.addTab(s.session_id, s.name);
        recovered++;
      }
    } catch (e) {
      console.warn("session recovery failed", e);
    }
    // Same flow for local shells - backend kept them alive across the
    // UI reload; the tab disappeared but the PTY didn't.
    try {
      const liveLocal = (await api.localShellList()) ?? [];
      for (const s of liveLocal) {
        if (sessions.tabs.find((t) => t.sessionId === s.session_id)) continue;
        sessions.add({
          sessionId: s.session_id,
          connectionId: s.connection_id,
          name: s.name || s.display,
          hostname: s.kind,
          kind: "local",
          status: "connected",
        });
        paneTabs.addTab(s.session_id, s.name || s.display);
        recovered++;
      }
    } catch (e) {
      console.warn("local shell recovery failed", e);
    }
    // And Kafka tabs: the cluster handle and its consumers outlive the UI;
    // the pane takes its topic tabs and consumers back from the backend.
    try {
      for (const k of await kafkaTabs.refresh()) {
        if (sessions.tabs.find((t) => t.sessionId === k.id)) continue;
        sessions.add({
          sessionId: k.id,
          connectionId: k.connection_id,
          name: `${k.name} (Kafka)`,
          hostname: k.bootstrap.join(","),
          kind: "kafka",
          status: "connected",
        });
        paneTabs.addKafkaTab(k.id, `${k.name} (Kafka)`);
        recovered++;
      }
    } catch (e) {
      console.warn("kafka recovery failed", e);
    }
    // Database tabs the same way: the handle and its query sessions outlive
    // the UI; the pane takes its tab list back from the backend.
    try {
      for (const d of await dbTabs.refresh()) {
        if (sessions.tabs.find((t) => t.sessionId === d.id)) continue;
        sessions.add({
          sessionId: d.id,
          connectionId: d.connection_id,
          name: dbTabTitle(d),
          hostname: d.addr,
          kind: "db",
          status: "connected",
        });
        paneTabs.addDbTab(d.id, dbTabTitle(d));
        recovered++;
      }
    } catch (e) {
      console.warn("db recovery failed", e);
    }
    // Reopen the tabs from the last quit (opt-in, cold start only -
    // if recovery brought anything back this was a UI reload and the
    // backend sessions are already live).
    // A question about protected connections must not hold those tunnels back:
    // nobody may be at the screen.
    lastSession.restoreOnStartup(recovered, () => void api.tunnelsAutostart().catch(console.warn)).catch(console.warn).finally(() => {
      // Tunnels marked "start on app launch". After the restore prompt so
      // a host-key or login prompt from a tunnel does not stack on it;
      // the backend acts once per process, so a UI reload or a second
      // unlock does not restart tunnels stopped by hand.
      api.tunnelsAutostart().catch(console.warn);
      // Ask about installing only once the startup flow is done: the
      // vault is open, the tree is loaded and the session-restore
      // prompt (which is also a dialog) has had its turn. Stacking two
      // modals, or raising one over an empty window, is worse than
      // either on its own.
      if (installOfferAsked) return;
      installOfferAsked = true;
      void askAboutInstall();
      // Standing integration problems (a handler left pointing at a
      // binary that has since moved). Checked once at startup; the
      // Settings section refreshes it whenever one is fixed.
      void desktopAlerts.refresh();
    });
  }

  // Continuous last-session snapshot: any tab/session mutation
  // schedules a coalesced save. Gated inside the store until the
  // startup restore decision has been made. pagehide flushes any
  // pending write so quitting right after opening a tab keeps it.
  // The snapshot itself is the dependency: serializing reads every tab,
  // pane and session it saves, so the effect reruns on any change that
  // alters what would be written. Reading only paneTabs.tabs and
  // sessions.tabs tracked the array fields, not their contents - a tab
  // added with push() never triggered a save, and the last session
  // came back missing the tabs opened last.
  $effect(() => {
    lastSession.schedule(lastSession.snapshot());
  });
  $effect(() => {
    const flush = () => lastSession.flush(true);
    window.addEventListener("pagehide", flush);
    return () => window.removeEventListener("pagehide", flush);
  });

  // Compact title bar: double-clicking the empty part of the tab bar
  // maximises like a native title bar. macOS gets this from the runtime
  // (it maps a double-click on a drag region to the system action).
  function onTitlebarDblClick(e: MouseEvent) {
    if (!windowChrome.ownControls) return;
    const t = e.target as HTMLElement;
    if (t.closest("button, input, select, a, [role=menu]")) return;
    void Window.ToggleMaximise();
  }
</script>

<svelte:window onkeydown={onGlobalKey} ondragover={onWindowDragOver} ondrop={onWindowDrop} />

{#if isLogtailWindow}
  <!-- Standalone log-tail window: embedded stream view re-attaching to the
       backend tail. -->
  <LogTailWindow sessionId={logtailSession!} />
  <ToastHost />
  <TooltipHost />
{:else if isDetached}
  <!-- Detached window: shared backend, slim UI. The vault is already
       unlocked in the main process (otherwise the user couldn't have
       opened a tab to detach), so we skip VaultGate entirely. -->
  <DetachedWindow detachedTabKey={detachedTab!} windowName={detachedWindowName} />
  <!-- Its panes ask too (sharing a marked session with an LLM). -->
  <ConfirmModal />
  <ToastHost />
  <TooltipHost />
{:else}

{#if windowChrome.ownControls}
  <WindowControls />
{/if}
{#if windowChrome.active && !vaultReady}
  <!-- The tab bar is hidden behind the vault gate: keep a strip to move
       the window by until it is unlocked. -->
  <div class="titlebar-strip" class:mac={windowChrome.mac}></div>
{/if}

{#if !vaultReady}
  <VaultGate
    onUnlocked={onVaultReady}
    onSkip={onVaultReady}
    allowAutoUnlock={!suppressAutoUnlock}
  />
{/if}

{#if showSnippetPalette && vaultReady}
  <SnippetPalette onClose={() => {
    showSnippetPalette = false;
    if (view.tab === "terminal") focusActivePane();
  }} />
{/if}

{#if showPalette && vaultReady}
  <QuickPalette actions={[...paletteActions, ...kafkaPaletteActions(), ...savedCommandActions()]} onClose={() => {
    showPalette = false;
    if (view.tab === "terminal") focusActivePane();
  }} />
{/if}

{#if showShortcuts}
  <div
    class="shortcuts-backdrop"
    role="presentation"
    onclick={() => (showShortcuts = false)}
  ></div>
  <div class="shortcuts" role="dialog" aria-label="Help">
    <header>
      <h2>Help</h2>
      <button class="x" onclick={() => (showShortcuts = false)} aria-label="Close">×</button>
    </header>
    <!-- Where to read more: the user guide is published as the wiki. -->
    <div class="help-links">
      <button onclick={() => api.openURL("https://github.com/fpenezic/ssh-tool/wiki")}>User guide</button>
      <button onclick={() => api.openURL("https://github.com/fpenezic/ssh-tool/releases")}>What's new</button>
      <button onclick={() => api.openURL("https://github.com/fpenezic/ssh-tool/issues")}>Report a problem</button>
    </div>
    <h3 class="help-sub">Keyboard shortcuts</h3>
    <dl>
      <dt><kbd>Ctrl</kbd>+<kbd>K</kbd></dt>
      <dd>Quick palette - jump to a connection, credential, or setting</dd>
      <dt><kbd>Ctrl</kbd>+<kbd>Shift</kbd>+<kbd>P</kbd></dt>
      <dd>Snippet palette - send a saved snippet into the active terminal (broadcast aware)</dd>
      <dt><kbd>Ctrl</kbd>+<kbd>Shift</kbd>+<kbd>F</kbd></dt>
      <dd>Find in terminal scrollback (F3 / Shift+F3 to step through matches)</dd>
      <dt><kbd>Ctrl</kbd>+<kbd>Shift</kbd>+<kbd>C</kbd> / <kbd>Ctrl</kbd>+<kbd>Shift</kbd>+<kbd>V</kbd></dt>
      <dd>Terminal copy / paste (Windows + Linux). macOS: <kbd>Cmd</kbd>+<kbd>C</kbd> / <kbd>Cmd</kbd>+<kbd>V</kbd>.</dd>
      <dt><kbd>Ctrl</kbd>+wheel</dt>
      <dd>Terminal font zoom</dd>
      <dt>Middle-click tab</dt>
      <dd>Close tab</dd>
      <dt>Drag tab → tab label</dt>
      <dd>Reorder. Drop onto a pane edge to split. Hover over a non-source tab during a drag to activate it.</dd>
      <dt>Ctrl-click / Shift-click in tree</dt>
      <dd>Multi-select connections or dynamic-inventory entries (Shift = range)</dd>
      <dt><kbd>F2</kbd> in tree</dt>
      <dd>Rename the selected connection or folder in place (Enter saves, Esc cancels)</dd>
      <dt><kbd>Delete</kbd> in tree</dt>
      <dd>Delete the selection (confirm dialog lists everything affected)</dd>
    </dl>
  </div>
{/if}

<div class="app">
  <nav
    class="tabs"
    class:titlebar={windowChrome.active}
    class:mac={windowChrome.mac}
    class:own-controls={windowChrome.ownControls}
    ondblclick={onTitlebarDblClick}
    use:titlebarLift={windowChrome.active}
  >
    <div class="tabs-group tabs-left">
      <button class:active={view.tab === "connections"} onclick={() => view.setTab("connections")} title="Connections">
        <IconHost size={14} /> <span class="tab-label">Connections</span>
      </button>
      <button class:active={view.tab === "credentials"} onclick={() => view.setTab("credentials")} title="Credentials">
        <IconKey size={14} /> <span class="tab-label">Credentials</span>
      </button>
      <button class:active={view.tab === "settings"} onclick={() => view.setTab("settings")} title="Settings">
        <IconSettings size={14} /> <span class="tab-label">Settings</span>
      </button>
      {#if sessions.tabs.length > 0}
        {@const liveCount = sessions.tabs.filter(
          (s) => s.status === "connected" || s.status === "connecting" || s.status === "reconnecting"
        ).length}
        {@const allConnected = liveCount === sessions.tabs.length}
        <button class:active={view.tab === "terminal"} onclick={() => view.setTab("terminal")} title="Terminal">
          <IconTerminal size={14} /> <span class="tab-label">Terminal</span>
          <span class="count" class:all-connected={allConnected}>{liveCount}</span>
        </button>
      {/if}
    </div>
    <div class="tabs-group tabs-right">
    {#if !isMobile}
    <div class="term-menu-wrap" use:dismiss={{ onDismiss: () => (termMenuOpen = false), enabled: termMenuOpen, blur: false }}>
      <button
        class="search-btn"
        onclick={() => { termMenuOpen = false; openLocalShell(); }}
        title="Open the default local shell as a tab (set the default in Settings > Shells)"
      >
        <IconTerminal size={14} /> {localShellButtonLabel}
      </button>
      <button
        class="search-btn chev"
        onclick={() => (termMenuOpen = !termMenuOpen)}
        title="More terminal options"
      >▾</button>
      {#if termMenuOpen}
        <div class="term-menu" role="menu">
          {#each localShellOptions as opt (opt.kind)}
            <button onclick={() => { openLocalShell(opt.kind); termMenuOpen = false; }}>
              {opt.label}
              <span class="dim">
                {localShellPrefs.kind === opt.kind ? "default" : "in-app tab"}
              </span>
            </button>
          {/each}
          <div class="term-menu-sep"></div>
          <div class="term-menu-default-row">
            <label>
              <span class="dim">Default for plain click</span>
              <select
                value={localShellPrefs.kind}
                onchange={(e) => localShellPrefs.set(((e.target as HTMLSelectElement).value) as LocalShellKind)}
              >
                <option value="">Auto (backend picks)</option>
                {#each localShellOptions as opt (opt.kind)}
                  <option value={opt.kind}>{opt.label}</option>
                {/each}
              </select>
            </label>
          </div>
          <div class="term-menu-sep"></div>
          <button onclick={() => { openNativeTerminal(); termMenuOpen = false; }}>
            External OS terminal
            <span class="dim">opens a separate window</span>
          </button>
        </div>
      {/if}
    </div>
    {/if}
    <button
      class="search-btn"
      onclick={() => (showPalette = true)}
      title="Search connections (Ctrl+K)"
    >
      <IconSearch size={14} /> <span class="tab-label">Search</span>
    </button>
    <button
      class="search-btn"
      onclick={() => (showShortcuts = !showShortcuts)}
      title="Help: user guide and keyboard shortcuts"
      aria-label="Help"
    >?</button>
    </div><!-- /tabs-right -->
  </nav>

  <!--
    All three tab views stay mounted; only display switches. This keeps
    xterm instances alive (preserving scrollback) and PortForwards /
    Terminal etc. don't lose state when the user briefly visits another
    tab.
  -->
  <div class="body">
    {#if isMobile}
      <!-- Mobile: a single full-width pane. Show the list, or (when an item
           is selected) a Back bar + the detail. No split grid, no resize
           handle - those are desktop-only and were overflowing the viewport. -->
      <div class="view mobile-pane" class:active={view.tab === "connections"}>
        {#if mobileShowDetail}
          <button class="mobile-back" onclick={mobileBack} aria-label="Back to list">‹ Back</button>
          <div class="mobile-detail-body"><DetailPane /></div>
        {:else}
          <Sidebar />
        {/if}
      </div>
      <div class="view mobile-pane" class:active={view.tab === "credentials"}>
        {#if mobileShowCredDetail}
          <button class="mobile-back" onclick={mobileBack} aria-label="Back to list">‹ Back</button>
          <div class="mobile-detail-body">
            <CredentialDetail onCreateCredential={(folderId) => { createTargetFolderId = folderId; showCreate = true; }} />
          </div>
        {:else}
          <CredentialList onCreate={() => { createTargetFolderId = null; showCreate = true; }} />
        {/if}
      </div>
    {:else}
      <div
        class="view split"
        class:active={view.tab === "connections"}
        style="--sidebar-width: {layoutPrefs.sidebarWidth}px"
      >
        <Sidebar />
        <ResizeHandle
          width={layoutPrefs.sidebarWidth}
          onResize={(px) => layoutPrefs.setSidebarWidth(px)}
        />
        <DetailPane />
      </div>
      <div
        class="view split"
        class:active={view.tab === "credentials"}
        style="--sidebar-width: {layoutPrefs.sidebarWidth}px"
      >
        <CredentialList onCreate={() => { createTargetFolderId = null; showCreate = true; }} />
        <ResizeHandle
          width={layoutPrefs.sidebarWidth}
          onResize={(px) => layoutPrefs.setSidebarWidth(px)}
        />
        <CredentialDetail onCreateCredential={(folderId) => { createTargetFolderId = folderId; showCreate = true; }} />
      </div>
    {/if}
    <div class="view full" class:active={view.tab === "settings"}>
      <Settings />
    </div>
    {#if paneTabs.tabs.length > 0}
      <div class="view full" class:active={view.tab === "terminal"}>
        <TerminalArea />
      </div>
    {/if}
  </div>

  {#if vaultReady}
    <StatusBar />
  {/if}

  <ToastHost />
  <TooltipHost />

  {#if showCreate}
    <CredentialCreate
      defaultFolderId={createTargetFolderId}
      onClose={() => { showCreate = false; createTargetFolderId = null; }}
    />
  {/if}

  {#if hostKeyStore.pending}
    <HostKeyModal
      challengeId={hostKeyStore.pending.challengeId}
      hostname={hostKeyStore.pending.hostname}
      port={hostKeyStore.pending.port}
      keyType={hostKeyStore.pending.keyType}
      fingerprint={hostKeyStore.pending.fingerprint}
      status={hostKeyStore.pending.status}
      oldFingerprint={hostKeyStore.pending.oldFingerprint}
      keyB64={hostKeyStore.pending.keyB64}
      queueLength={Math.max(0, hostKeyStore.queue.length - 1)}
      unknownCount={hostKeyStore.queue.filter((q) => q.status === "unknown").length}
      unknowns={hostKeyStore.queue.filter((q) => q.status === "unknown")}
      onRespond={async (accept, remember) => {
        const c = hostKeyStore.pending!;
        // Shift first so the next queued challenge is rendered
        // immediately; the IPC call awaits but the UI doesn't block.
        hostKeyStore.clear();
        if (hostKeyStore.queue.length === 0) api.clearAttention().catch(() => {});
        await api.sshRespondHostKey(c.challengeId, accept, remember, c.hostname, c.port, c.keyType, c.keyB64, c.fingerprint);
      }}
      onAcceptAll={() => {
        // Trust & remember every queued UNKNOWN host at once (a bulk
        // Connect-all). "changed" keys are a possible MITM, so they stay
        // in the queue for individual review. Pull the unknowns out of the
        // store up front, then answer each - each challenge has its own
        // blocked goroutine keyed by challengeId, so order doesn't matter.
        const unknowns = hostKeyStore.queue.filter((q) => q.status === "unknown");
        hostKeyStore.queue = hostKeyStore.queue.filter((q) => q.status !== "unknown");
        if (hostKeyStore.queue.length === 0) api.clearAttention().catch(() => {});
        for (const c of unknowns) {
          api.sshRespondHostKey(c.challengeId, true, true, c.hostname, c.port, c.keyType, c.keyB64, c.fingerprint).catch(() => {});
        }
      }}
    />
  {/if}

  {#if authPromptStore.pending}
    <!-- Keyed per prompt: a queued prompt gets a fresh modal (its own
         answers and Remember box), not the previous one's state. -->
    {#key authPromptStore.pending.promptId}
    {#if authPromptStore.pending.kind === "vpn"}
      {@const p = authPromptStore.pending}
      <OpenAskModal
        title={`Connect VPN ${p.name ?? ""}?`}
        text={p.onItsOwn ? "A tab that reconnects, or a program that uses the app's proxy, needs it." : !p.label ? "What you are opening goes through it."
          : p.fromShell ? `A command in a local shell wants to go to ${p.label}, which is reached through it.` : `${p.label} is reached through it.`}
        note={p.onItsOwn ? "With Not now nothing of that kind asks again until you connect the VPN or open something that uses it." : ""}
        okLabel="Connect"
        unasked={!!p.onItsOwn || !!p.fromShell}
        onRespond={answerAuthPrompt}
      />
    {:else if authPromptStore.pending.kind === "shell"}
      {@const p = authPromptStore.pending}
      <OpenAskModal
        title={`Open ${p.name ?? ""} from the local shell?`}
        text={`A command in a local shell wants to go to ${p.label}. This connection asks before it is opened.`}
        note="Open counts until that shell is closed."
        okLabel="Open"
        noLabel="Do not open"
        unasked
        onRespond={answerAuthPrompt}
      />
    {:else}
    <AuthPromptModal
      promptId={authPromptStore.pending.promptId}
      kind={authPromptStore.pending.kind}
      label={authPromptStore.pending.label}
      host={authPromptStore.pending.host}
      port={authPromptStore.pending.port}
      user={authPromptStore.pending.user}
      name={authPromptStore.pending.name}
      instruction={authPromptStore.pending.instruction}
      rememberFor={authPromptStore.pending.rememberFor}
      saveFor={authPromptStore.pending.saveFor}
      saveLocked={authPromptStore.pending.saveLocked}
      rememberOff={authPromptStore.pending.rememberOff}
      canSwitchUser={authPromptStore.pending.canSwitchUser}
      refused={authPromptStore.pending.refused}
      jumpName={authPromptStore.pending.jumpName}
      jumpStep={authPromptStore.pending.jumpStep}
      jumpSteps={authPromptStore.pending.jumpSteps}
      questions={authPromptStore.pending.questions}
      queueLength={Math.max(0, authPromptStore.queue.length - 1)}
      onRespond={answerAuthPrompt}
    />
    {/if}
    {/key}
  {/if}

  {#if mcpApprovalStore.pending}
    <!-- Keyed per request: the next queued request gets a fresh dialog, so
         focus starts on Deny again instead of staying on the button the
         previous answer used (an Enter would approve it unseen). -->
    {#key mcpApprovalStore.pending.approvalId}
    <McpApprovalModal
      sessionName={mcpApprovalStore.pending.sessionName}
      kind={mcpApprovalStore.pending.kind}
      command={mcpApprovalStore.pending.command}
      explanation={mcpApprovalStore.pending.explanation}
      risks={mcpApprovalStore.pending.risks ?? []}
      sudoPassword={mcpApprovalStore.pending.sudoPassword}
      sudoRemember={mcpApprovalStore.pending.sudoRemember}
      queueLength={Math.max(0, mcpApprovalStore.queue.length - 1)}
      onRespond={async (decision) => {
        const a = mcpApprovalStore.pending!;
        mcpApprovalStore.shift();
        if (mcpApprovalStore.queue.length === 0) api.clearAttention().catch(() => {});
        await api.mcpApprovalRespond(a.approvalId, decision);
      }}
    />
    {/key}
  {/if}

  {#if factsApproval}
    {#key factsApproval.approval_id}
    <McpFactsApprovalModal
      req={factsApproval}
      onRespond={async (approve, ids) => {
        const r = factsApproval!;
        factsApprovals = factsApprovals.slice(1);
        api.clearAttention().catch(() => {});
        await api.mcpFactsApprovalRespond(r.approval_id, approve, ids);
      }}
    />
    {/key}
  {/if}

  {#if planApproval}
    {#key planApproval.approval_id}
    <McpPlanApprovalModal
      preview={planApproval}
      onRespond={async (decision) => {
        const p = planApproval!;
        planApprovals = planApprovals.slice(1);
        api.clearAttention().catch(() => {});
        await api.mcpApprovalRespond(p.approval_id, decision);
      }}
    />
    {/key}
  {/if}

  {#if shareApprovalStore.pending}
    <!-- Keyed: the next guest gets a dialog of its own, focus on Deny. -->
    {#key shareApprovalStore.pending.approvalId}
    <ShareApprovalModal
      remoteIp={shareApprovalStore.pending.remoteIp}
      joinCode={shareApprovalStore.pending.joinCode}
      level={shareApprovalStore.pending.level}
      queueLength={Math.max(0, shareApprovalStore.queue.length - 1)}
      onRespond={async (decision) => {
        const a = shareApprovalStore.pending!;
        shareApprovalStore.shift();
        if (shareApprovalStore.queue.length === 0) api.clearAttention().catch(() => {});
        await api.shareApprovalRespond(a.approvalId, decision);
      }}
    />
    {/key}
  {/if}

  {#if quitPromptCount !== null}
    <div class="overlay" role="presentation">
      <div class="quit-modal" role="dialog" aria-modal="true">
        <h2>Quit ssh-tool?</h2>
        <p>
          {quitPromptCount} active SSH session{quitPromptCount === 1 ? "" : "s"}{#if quitTunnels > 0}{" "}({quitTunnels === quitPromptCount ? "all" : quitTunnels} of them tunnel{quitTunnels === 1 ? "" : "s"}){/if}
          will be disconnected.
        </p>
        <div class="actions">
          <button onclick={confirmQuitCancel}>Cancel</button>
          <button class="danger" onclick={confirmQuitAccept}>
            Disconnect and quit
          </button>
        </div>
      </div>
    </div>
  {/if}

  {#if dynEditor.open}
    <DynamicFolderEditor
      parentId={dynEditor.parentId}
      existingFolderId={dynEditor.existingFolderId}
      initialProvider={dynEditor.provider}
      onClose={() => dynEditor.close()}
    />
  {/if}

  {#if sshHostModal.pending}
    <SshConfigHostModal />
  {/if}

  <ContextMenu />
  <FleetModals />
  {#if exportModal.open}
    <ExportConnectionsModal
      connectionIds={exportModal.connectionIds}
      folderIds={exportModal.folderIds}
      suggestedName={exportModal.suggestedName}
      onClose={() => exportModal.close()}
    />
  {/if}
  {#if catalogs.enroll}
    <EnrollModal url={catalogs.enroll.url} code={catalogs.enroll.code} network={catalogs.enroll.network ?? ""} onClose={() => (catalogs.enroll = null)} />
  {/if}
  {#if publishModal.open}
    <PublishModal folderId={publishModal.folderId} folderName={publishModal.folderName} connId={publishModal.connId} presetTarget={publishModal.targetUUID} presetCatalog={publishModal.catalogId} onClose={() => publishModal.close()} />
  {/if}
  <RecordingsModal />
  <PromptModal />
  <LinkConnectionModal />
  {#if connectionCheck.connId}{#key connectionCheck.connId}<ConnectionCheckModal connId={connectionCheck.connId} />{/key}{/if}
  <LoginModal />
  <QuickConnectModal />
  <ConfirmModal />
  <CatalogBindModal />
  <CatalogLocalModal />
  <PresenceTakeoverModal />

  {#if connectionActions.movePending}
    <FolderPicker
      title={connectionActions.movePending.title}
      excludeIds={connectionActions.movePending.excludeIds}
      onPick={(id) => connectionActions.commitMove(id)}
      onCancel={() => connectionActions.cancelMove()}
    />
  {/if}

  {#if connectionActions.deleteItems.length > 0}
    <DeleteConfirm
      items={connectionActions.deleteItems}
      onConfirm={() => connectionActions.commitDelete()}
      onCancel={() => connectionActions.cancelDelete()}
    />
  {/if}
</div>
{/if}

<style>
  :global(html, body) {
    margin: 0;
    height: 100%;
    background: var(--base);
    color: var(--text);
    font-family: system-ui, -apple-system, sans-serif;
    font-size: var(--ui-font-size, 13px);
  }
  :global(*) { box-sizing: border-box; }
  :global(:root) { --titlebar-h: 32px; }
  .app {
    display: grid;
    /* Tab row was 36px fixed; that clipped the second row when the
       nav wrapped (Connections / Credentials / Settings / Terminal /
       Local shell / Search couldn't fit on a single line). auto
       grows to whatever wrapped height the nav needs and the
       content row below shrinks to compensate. */
    grid-template-rows: auto 1fr auto;
    height: 100vh;
    overflow: hidden;
    /* Grid columns default to min-content as their floor; without this a
       wide child (a form field, a long path) blows the column past the
       viewport and the whole app scrolls sideways. min-width:0 lets the
       single column shrink so children must wrap/scroll within it. */
    min-width: 0;
    max-width: 100vw;
  }
  .tabs {
    display: flex;
    flex-wrap: wrap;
    justify-content: space-between;
    background: var(--mantle);
    border-bottom: 1px solid var(--surface0);
    padding: 0 0.5rem;
    gap: 0.25rem 0.5rem;
  }
  /* Compact title bar: the tab bar is the window's drag region. The
     custom property inherits, so everything clickable opts back out. */
  .tabs.titlebar {
    --wails-draggable: drag;
    min-height: var(--titlebar-h);
    user-select: none;
  }
  .tabs.titlebar :global(:is(button, input, select, a, label, [role="menu"])) {
    --wails-draggable: no-drag;
  }
  /* A modal is open (titlebarLift): the bar sits above its backdrop and
     still moves the window; the shield keeps the tabs out of reach. */
  .tabs.titlebar:global(.lifted) { position: relative; z-index: 10000; }
  .tabs.titlebar:global(.lifted)::after { content: ""; position: absolute; inset: 0; }
  /* Room for the native traffic lights (macOS) or our own window
     buttons (WindowControls, 3 x 44px). */
  .tabs.titlebar.mac { padding-left: 78px; }
  .tabs.titlebar.own-controls { padding-right: calc(132px + 0.5rem); }
  .titlebar-strip {
    position: fixed;
    top: 0;
    left: 0;
    right: 132px;
    height: var(--titlebar-h);
    z-index: 10000;
    --wails-draggable: drag;
  }
  .titlebar-strip.mac { right: 0; }
  .tabs-group {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.25rem;
  }
  /* Right-side group sticks to the end of the row; when the window
     is narrow enough that left + right won't both fit, the wrap
     pushes the whole right group onto a new line - Local shell +
     Search stay clickable instead of disappearing off-screen. */
  .tabs-right { margin-left: auto; }
  .tabs button {
    background: transparent;
    border: 0;
    color: var(--overlay0);
    cursor: pointer;
    padding: 0.4rem 0.85rem;
    font: inherit;
    border-bottom: 2px solid transparent;
    margin-top: 0.2rem;
    display: flex;
    align-items: center;
    gap: 0.35rem;
  }
  .tabs button:hover { color: var(--text); }
  .tabs button.active { color: var(--text); border-bottom-color: var(--primary); }
  .search-btn {
    color: var(--subtext0);
    display: inline-flex;
    align-items: center;
    gap: 0.4rem;
  }
  .term-menu-wrap { position: relative; display: inline-flex; }
  .search-btn.chev { padding: 0 0.3rem; min-width: 18px; }
  .term-menu {
    position: absolute;
    top: 100%;
    right: 0;
    margin-top: 4px;
    background: var(--base);
    border: 1px solid var(--surface1);
    border-radius: var(--r-sm);
    min-width: 240px;
    box-shadow: 0 8px 24px rgba(0,0,0,0.5);
    z-index: 80;
    padding: 0.2rem 0;
  }
  .term-menu button {
    display: flex;
    align-items: center;
    justify-content: space-between;
    width: 100%;
    background: transparent;
    color: var(--text);
    border: 0;
    padding: 0.4rem 0.7rem;
    font: inherit;
    font-size: var(--fs-sm);
    text-align: left;
    cursor: pointer;
  }
  .term-menu button:hover { background: var(--surface0); }
  .term-menu .dim { color: var(--overlay0); font-size: var(--fs-xs); margin-left: 1rem; }
  .term-menu-sep { height: 1px; background: var(--surface0); margin: 0.2rem 0; }
  .term-menu-default-row {
    padding: 0.4rem 0.7rem;
  }
  .term-menu-default-row label {
    display: flex;
    flex-direction: column;
    gap: 0.25rem;
    font-size: var(--fs-sm);
  }
  .term-menu-default-row select {
    background: var(--mantle);
    color: var(--text);
    border: 1px solid var(--surface1);
    border-radius: var(--r-sm);
    padding: 0.25rem 0.4rem;
    font: inherit;
    font-size: var(--fs-sm);
  }
  .count {
    background: var(--surface0);
    color: var(--subtext0);
    font-size: var(--fs-xs);
    padding: 0.1rem 0.45rem;
    border-radius: var(--r-md);
    font-weight: 600;
  }
  .count.all-connected {
    background: color-mix(in oklab, var(--green) 20%, var(--bg-panel));
    color: var(--tint-text, var(--green-text));
  }
  .body { position: relative; overflow: hidden; min-height: 0; }
  /*
    Tab views stack absolutely on top of each other; only .active is
    visible. Keeping all mounted preserves xterm scrollback + form state
    when the user switches tabs.
   */
  .view {
    position: absolute;
    inset: 0;
    overflow: hidden;
    min-height: 0;
    opacity: 0;
    pointer-events: none;
    z-index: 0;
  }
  .view.active {
    opacity: 1;
    pointer-events: auto;
    z-index: 1;
  }
  .view.split {
    display: grid;
    /* sidebar | handle | detail. Sidebar width is driven by the
       inline --sidebar-width var which the layoutPrefs store updates
       during drag, then persists to settings. */
    grid-template-columns: var(--sidebar-width, 320px) auto 1fr;
  }
  /* Let grid children shrink below their content width (default grid item
     min-width is auto = content size), so a wide form/path inside the
     detail pane scrolls within the pane instead of widening the column. */
  .view.split > :global(*) { min-width: 0; }
  .view.full {
    display: flex;
  }

  /* Mobile: compact the top nav. The tab/search labels are dropped so the
     icons fit on a single row instead of wrapping to three. Active tab
     keeps its label for orientation. Tighter padding reclaims vertical
     space for content. */
  @media (max-width: 640px) {
    .tabs {
      flex-wrap: nowrap;
      overflow-x: auto;
      scrollbar-width: none;
      padding: 0 0.25rem;
      gap: 0.1rem;
    }
    .tabs::-webkit-scrollbar { display: none; }
    .tabs-group { flex-wrap: nowrap; flex: 0 0 auto; }
    .tabs button { padding: 0.4rem 0.5rem; }
    /* Hide labels except on the active tab (keeps a text anchor for the
       current view); inactive tabs are icon-only. */
    .tabs button:not(.active) .tab-label { display: none; }
    .search-btn .tab-label { display: none; }
  }

  /* Mobile single-pane view: one full-width column. When a list item is
     selected the markup swaps to a Back bar + the detail body; otherwise
     it shows the list. No split grid / resize handle on mobile (those
     overflow a phone). The .view absolute-positioning + .active toggle is
     shared with the desktop views above. */
  .mobile-pane {
    display: flex;
    flex-direction: column;
    min-width: 0;
    overflow: hidden;
  }
  .mobile-pane > :global(*) { min-width: 0; }
  /* The list (Sidebar / CredentialList) fills the pane and scrolls. */
  .mobile-pane > :global(:only-child) { flex: 1; min-height: 0; }
  .mobile-detail-body {
    flex: 1;
    min-height: 0;
    min-width: 0;
    overflow: auto;
  }
  .mobile-back {
    display: flex;
    align-items: center;
    gap: 0.25rem;
    flex: 0 0 auto;
    width: 100%;
    padding: 0.55rem 0.8rem;
    background: var(--bg-elevated);
    color: var(--blue-text);
    border: 0;
    border-bottom: 1px solid var(--border);
    font: inherit;
    font-size: var(--fs-md);
    text-align: left;
    cursor: pointer;
  }
  /* The single child (Settings / TerminalArea) fills the view so its
     own internal grid gets a real height - otherwise the Settings
     sidebar collapses to its content height and leaves an empty strip
     below it. */
  .view.full > :global(*) {
    flex: 1;
    min-width: 0;
    min-height: 0;
  }

  .overlay {
    position: fixed; inset: 0;
    background: rgba(0,0,0,0.55);
    display: flex; align-items: center; justify-content: center;
    /* The quit prompt must never hide behind another modal (the
       recordings player sits at 1000, ConfirmModal at 9500) - a
       user who can't see it just thinks quit is broken. */
    z-index: 9600;
  }
  .quit-modal {
    background: var(--base);
    color: var(--text);
    border: 1px solid var(--surface1);
    border-radius: var(--r-md);
    padding: 1rem 1.2rem;
    min-width: 320px;
    max-width: 460px;
    box-shadow: 0 10px 40px rgba(0,0,0,0.5);
  }
  .quit-modal h2 { margin: 0 0 0.5rem 0; font-size: var(--fs-md); }
  .quit-modal p { margin: 0 0 1rem 0; color: var(--subtext0); font-size: var(--fs-sm); }
  .quit-modal .actions { display: flex; gap: 0.5rem; justify-content: flex-end; }
  .quit-modal button {
    background: var(--surface0); color: var(--text);
    border: 0; padding: 0.4rem 0.8rem; border-radius: var(--r-sm);
    font: inherit; font-size: var(--fs-sm); cursor: pointer;
  }
  .quit-modal button:hover { background: var(--surface1); }
  .quit-modal button.danger { background: var(--red); color: var(--on-accent); font-weight: 600; }
  .quit-modal button.danger:hover { background: var(--maroon); }

  .shortcuts-backdrop {
    position: fixed; inset: 0;
    background: rgba(0,0,0,0.5);
    z-index: 9000;
  }
  .shortcuts {
    position: fixed;
    top: 50%; left: 50%;
    transform: translate(-50%, -50%);
    width: min(640px, 92vw);
    max-height: 80vh;
    background: var(--base);
    border: 1px solid var(--surface0);
    border-radius: var(--r-md);
    z-index: 9001;
    overflow: hidden;
    display: flex; flex-direction: column;
    color: var(--text);
  }
  .shortcuts header {
    display: flex; justify-content: space-between; align-items: center;
    padding: 0.6rem 1rem;
    background: var(--mantle);
    border-bottom: 1px solid var(--surface0);
  }
  .shortcuts h2 { font-size: var(--fs-md); margin: 0; }
  .shortcuts .x {
    background: transparent; border: 0; color: var(--subtext0);
    font-size: var(--fs-xl); line-height: 1; cursor: pointer;
    padding: 0 0.3rem; border-radius: var(--r-sm);
  }
  .shortcuts .x:hover { background: var(--surface0); color: var(--text); }
  .help-links { display: flex; gap: 6px; flex-wrap: wrap; margin: 0 0 0.6rem; }
  .help-links button {
    background: var(--surface0); color: var(--text); border: 0; border-radius: var(--r-sm);
    padding: 0.4rem 0.85rem; cursor: pointer; font: inherit;
  }
  .help-links button:hover { background: var(--surface1); }
  .help-sub { margin: 0 0 0.3rem; font-size: var(--fs-sm); color: var(--subtext0); text-transform: uppercase; letter-spacing: 0.04em; }
  .shortcuts dl {
    margin: 0; padding: 0.75rem 1rem;
    overflow-y: auto;
    font-size: var(--fs-sm);
    display: grid;
    grid-template-columns: auto 1fr;
    gap: 0.5rem 1rem;
    align-items: baseline;
  }
  .shortcuts dt {
    white-space: nowrap;
    font-family: ui-monospace, monospace;
  }
  .shortcuts dd { margin: 0; color: var(--subtext0); }
  .shortcuts kbd {
    background: var(--surface0);
    border: 1px solid var(--surface1);
    border-bottom-width: 2px;
    border-radius: var(--r-sm);
    padding: 0.05rem 0.35rem;
    font-family: inherit;
    font-size: var(--fs-sm);
    color: var(--text);
  }
</style>
