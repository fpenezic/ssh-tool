<script module lang="ts">
  // The refresh error already toasted per dynamic folder, for the whole
  // app: a TreeNode is re-created by tree reloads (a delete, a move), and
  // per-instance state toasted the same stale error again each time.
  const toastedDynErrors = new Map<string, string>();
</script>

<script lang="ts">
  import { askOpen } from "./askOpen";
  import { splitHostInput } from "./hostInput";
  import { IconUser } from "./iconMap";
  import { ownLogin, type LoginValues } from "./ownLogin";
  import { fleet, folderHostIds, folderHostIdsLoaded, unloadedDynamicUnder, TLS_WARN_DAYS, type FleetTool } from "./fleetStore.svelte";
  import { IconAction, IconTable, IconShieldCheck, IconCompare, IconKeyRound as IconKeyRoundFleet, IconBastion, IconRouted, IconUpload } from "./iconMap";
  import { dynRef } from "./jumpRefs";
  import { credentials, tree, selection, drag, sessions, paneTabs, view, jumpChainHostnames, liveTree } from "./stores.svelte";
  import { errMsg } from "./connectErrors";
  import { catalogBindGate } from "./catalogBindGate.svelte";
  import { expandedConnections } from "./treeState.svelte";
  import { probeState } from "./probeState.svelte";
  import { tagFilter } from "./tagFilter.svelte.ts";
  import { nameFilter } from "./nameFilter.svelte.ts";
  import { appPrefs } from "./appPrefs.svelte";
  import { renameState } from "./renameState.svelte";
  import { api, type Folder } from "./api";
  import TreeNodeSelf from "./TreeNode.svelte";
  import Icon from "./Icon.svelte";
  import { IconFolder, IconHost, IconTunnel, IconLoading, IconX, IconStar, IconGlobe, dynamicEntryIcon,
    IconFolderPlus, IconKey, IconPencil, IconTrash, IconSettings, IconRefresh, IconPlay,
    IconExternalLink, IconCopy, IconDownload, IconMoveToFolder, IconTerminal, IconEyeOff, IconDisable, IconEnable } from "./iconMap";
  import { computeIntent, isInvalidDrop, applyDrop, applyMultiDrop, catalogDropKind, type DragKind, type DropIntent } from "./treeDnd";
  import { setMultiDragImage } from "./dragImage";
  import { contextMenu } from "./contextMenu.svelte.ts";
  import { publishModal } from "./publishModal.svelte.ts";
  import { exportModal } from "./exportModal.svelte.ts";
  import { connectionActions, withTakeover, syncCatalogWithTakeover } from "./connectionActions.svelte";
  import { tunnels } from "./tunnels.svelte.ts";
  import { sshHostModal, isSshConfigFolder, ownSshHost } from "./sshHostModal.svelte.ts";
  import { dynEditor } from "./dynEditor.svelte";
  import { showConfirm } from "./confirmModal.svelte.ts";
  import { showPrompt } from "./promptModal.svelte.ts";
  import { toast } from "./toast.svelte.ts";
  import { isMobile } from "./platform";
  import { catalogVisibility } from "./catalogVisibility.svelte";
  import TreeBookmarkRows from "./TreeBookmarkRows.svelte";
  import TreeDbRows from "./TreeDbRows.svelte";
  import TreeSessionRows from "./TreeSessionRows.svelte";
  import TreeSessionToggle from "./TreeSessionToggle.svelte";
  import { treeSessions } from "./treeSessions.svelte";
  import TreeBookmarkToggle from "./TreeBookmarkToggle.svelte";
  import TreeDbToggle from "./TreeDbToggle.svelte";
  import { dbTabs, dbTreeSelectedUnder } from "./dbState.svelte";
  import { treeBookmarks } from "./treeBookmarks.svelte";
  import { catalogs, catalogStateLabel } from "./catalog.svelte";
  import { IconUsers, IconAlertTriangle, IconLock, IconLink, IconActivity } from "./iconMap";
  import { connectionCheck } from "./connectionCheck.svelte";
  import { linkModal } from "./linkModal.svelte.ts";
  import { catalogLocal } from "./catalogLocal.svelte";
  import { IconSave } from "./iconMap";

  interface Props {
    folder: Folder;
    depth: number;
  }
  let { folder, depth }: Props = $props();

  // Shared catalogs: the root row shows the catalog's state with its
  // action one click away; catalog rows are read-only (no rename, move,
  // drop into); a skeleton folder is only an outline; a row that left its
  // catalog carries a warning and the keep / delete actions.
  const catRoot = $derived(folder.catalog_id && !folder.remote_uuid ? catalogs.byId(folder.catalog_id) : undefined);
  const catLabel = $derived(catRoot ? catalogStateLabel(catRoot) : null);
  const isCatalogRow = $derived(!!folder.catalog_id);
  // A catalog row a writer can move (dropped on another folder of the same
  // catalog, catalogDropKind "move"); the server checks the access again.
  const catalogMovable = (r: { catalog_id?: string | null; remote_uuid?: string | null; catalog_state?: string; catalog_skeleton?: boolean }, writable: boolean) =>
    !!r.catalog_id && !!r.remote_uuid && r.catalog_state !== "removed" && !r.catalog_skeleton && writable && !isMobile;

  function catRootAction(e: MouseEvent) {
    e.stopPropagation();
    if (!catRoot || !catLabel?.action) return;
    const id = catRoot.id;
    const fail = (what: string) => (err: unknown) => toast.err(`${what}: ${errMsg(err)}`, 8000);
    switch (catLabel.action) {
      case "signin": api.catalogSignIn(id).catch(fail("Sign in")); break;
      case "code": catalogs.startEnroll(catRoot.base_url, ""); break;
      case "cancel": api.catalogCancelSignIn(id).catch(() => {}); break;
      case "sync": syncCatalogWithTakeover(id).catch(fail("Sync")); break;
      case "unlock": view.setTab("credentials"); break;
      case "slots": catalogs.open(id, "slots"); break;
    }
  }

  // A connection whose settings (own or inherited from its catalog
  // folders) name a catalog record this user does not hold (deleted, or no
  // access). Binding cannot fix that, so it keeps a mark; an unbound slot
  // has none - the connect dialog asks for it (catalogBindGate).
  function catalogUnavailableRef(conn: { catalog_id?: string; overrides: unknown; folder_id: string | null }): boolean {
    if (!conn.catalog_id) return false;
    const has = (v: unknown) => JSON.stringify(v ?? {}).includes("cat-missing:");
    if (has(conn.overrides)) return true;
    for (let id = conn.folder_id, i = 0; id && i < 64; i++) {
      const f = tree.folderById(id);
      if (!f) break;
      if (has(f.settings)) return true;
      id = f.parent_id;
    }
    return false;
  }

  function removedItems(kind: "folders" | "connections", id: string, name: string) {
    return [
      { label: "Keep as local", iconComponent: IconFolderPlus, onSelect: async () => {
        try { await api.catalogKeepLocal(kind, id); toast.ok(`${name} is yours now`); await tree.load(); }
        catch (err) { toast.err("Keep as local: " + errMsg(err), 8000); }
      } },
      { label: "Delete", iconComponent: IconTrash, danger: true, onSelect: async () => {
        const ok = await showConfirm({ title: "Delete", message: `Delete "${name}"${kind === "folders" ? " and everything in it" : ""}? It left its catalog; your local settings on it go too.`, okLabel: "Delete", danger: true });
        if (!ok) return;
        try { await api.catalogDeleteRemoved(kind, id); await tree.load(); }
        catch (err) { toast.err("Delete: " + errMsg(err), 8000); }
      } },
    ];
  }

  let connectingId = $state<string | null>(null);
  let connectErrId = $state<string | null>(null);
  let connectErr   = $state<string | null>(null);

  // Dynamic-entry connect: hits SshConnectDynamic which builds a
  // synthetic Connection from the cached entry + the dynamic
  // folder's inherit cascade, then runs it through the standard
  // SSH layer. Stopped VMs get an extra confirm step.
  async function connectDynamic(folderId: string, entry: { id: string; name: string; hostname: string; status: string }) {
    // Through the selection guard (double-click, Enter): no connect while
    // an unsaved prompt says Stay.
    if (!selection.isDynamicEntrySelected(folderId, entry.id) && !(await selection.selectDynamicEntry(folderId, entry.id))) return;
    if (tree.isDynamicEntryDisabled(folderId, entry.id)) {
      toast.info(tree.dynamicDisabledHint(entry.name, folderId), 5000);
      return;
    }
    if (entry.status === "stopped") {
      const ok = await showConfirm({
        title: "Host is stopped",
        message:
          `${entry.name} is stopped in the provider.\n\nConnect anyway? ` +
          `(useful if the VM is reachable on another address or the status is stale.)`,
        okLabel: "Connect",
      });
      if (!ok) return;
    }
    if (!(await askOpen(["dyn:" + entry.id]))) return;
    const untrack = connectionActions.trackConnect("dyn:" + entry.id);
    try {
      // The folder's network profile live on another machine: offer the
      // take-over instead of a plain "not reachable".
      const out = await withTakeover(() => api.sshConnectDynamic(folderId, entry.id));
      if (!out.ok && out.cancelled) return;
      if (!out.ok) throw out.error;
      const res = out.value;
      sessions.add({
        sessionId: res.session_id,
        connectionId: "dyn:" + entry.id,
        name: entry.name,
        hostname: entry.hostname,
        status: "connected",
      });
      paneTabs.addTab(res.session_id, entry.name);
      view.setTab("terminal");
    } catch (e: any) {
      // Surface the failure on the dynamic entry detail pane
      // instead of a blocking alert. Selecting the entry switches
      // the right pane to DynamicEntryDetail, which renders the
      // error via connectionActions.lastConnectError keyed on the
      // synthetic dyn:<id>.
      connectionActions.recordConnectError("dyn:" + entry.id, e);
      selection.selectDynamicEntry(folderId, entry.id);
    } finally {
      untrack();
    }
  }

  async function quickConnect(connId: string, _name: string, _hostname: string) {
    if (connectingId === connId) return;
    // Every way in (click, double-click, Enter) goes through the selection
    // guard: a connect does not start while an unsaved prompt says Stay.
    if (!selection.isConnectionSelected(connId) && !(await selection.selectConnection(connId))) return;
    connectErrId = null;
    connectErr   = null;
    // Unbound catalog slots are asked for before the row says
    // "connecting"; Cancel leaves it as it was.
    if (!(await catalogBindGate([connId]))) return;
    connectingId = connId;
    const ok = await connectionActions.connectDefault(connId);
    const last = connectionActions.lastConnectError[connId];
    if (!ok && last) {
      // Surface a brief inline marker. The full error + debug log
      // lives in DetailPane via connectionActions.lastConnectError.
      errWasLive = liveConnIds.has(connId);
      connectErrId = connId;
      connectErr   = last?.message ?? "connect failed";
    }
    connectingId = null;
  }

  let lastClickId = "";
  let lastClickAt = 0;

  // Some WebView2 / WebKitGTK combinations strip modifier flags off
  // the `click` event when the target is `draggable="true"`. Capture
  // them on mousedown (which fires before dragstart) so handleConnClick
  // can still see them. Cleared after consumption.
  let lastMouseMods = { ctrl: false, meta: false, shift: false };
  function recordMods(e: MouseEvent) {
    lastMouseMods = {
      ctrl: e.ctrlKey,
      meta: e.metaKey,
      shift: e.shiftKey,
    };
  }

  function onDynRowClick(e: MouseEvent, folderId: string, entryId: string) {
    const ctrl = e.ctrlKey || lastMouseMods.ctrl;
    const meta = e.metaKey || lastMouseMods.meta;
    const shift = e.shiftKey || lastMouseMods.shift;
    lastMouseMods = { ctrl: false, meta: false, shift: false };
    if (shift) {
      // Range walks the VISIBLE entries only - what the user sees
      // is what gets picked. Without this filter, typing "vpn" to
      // narrow the list and then shift-clicking would still pull
      // in every hidden hostname between anchor and target. Hosts
      // come before guests; matches the visual bucket order
      // rendered below.
      const ordered = [
        ...dynamicBuckets.hosts.map((m) => m.id),
        ...dynamicBuckets.guests.map((m) => m.id),
      ];
      selection.rangeDynamic(folderId, entryId, ordered);
      return;
    }
    if (ctrl || meta) {
      selection.toggleDynamic(folderId, entryId);
      return;
    }
    void selectDynRow(folderId, entryId);
  }

  // Selecting the host row itself: a session or bookmark row under it
  // stops holding the selection, as on a saved connection's row.
  async function selectDynRow(folderId: string, entryId: string) {
    if (!(await selection.selectDynamicEntry(folderId, entryId))) return;
    if (!(await treeSessions.release())) return;
    treeBookmarks.selected = null;
    treeSessions.selected = null;
  }

  async function handleConnClick(e: MouseEvent, connId: string, name: string, hostname: string) {
    // Modifier flags come from the event or the last mousedown
    // (fallback for draggable-element WebView quirk).
    const ctrl = e.ctrlKey || lastMouseMods.ctrl;
    const meta = e.metaKey || lastMouseMods.meta;
    const shift = e.shiftKey || lastMouseMods.shift;
    lastMouseMods = { ctrl: false, meta: false, shift: false };

    console.debug("[tree] conn click", {
      ctrl, meta, shift,
      rawCtrl: e.ctrlKey, rawShift: e.shiftKey, rawMeta: e.metaKey,
      button: e.button, connId,
    });

    // Ctrl/Cmd+click toggles multi; Shift+click selects range within this
    // folder. Plain click clears multi and anchors here. Modifier clicks
    // never trigger the double-click quick-connect.
    if (shift) {
      // Cross-folder range - pass the full visible flat list so anchor
      // and target can sit under different parents. Honour the active
      // name/tag filters so a typed query narrows what the range
      // walker can pick up.
      selection.rangeConnection(
        connId,
        tree.flatVisibleConnectionIds(
          (cid) => tagFilter.connectionMatches(cid) && nameFilter.connectionMatches(cid),
        ),
      );
      return;
    }
    if (ctrl || meta) {
      selection.toggleConnection(connId);
      return;
    }
    const now = Date.now();
    // On Stay in the unsaved prompt nothing else happens: no double-click
    // connect to a row that did not get selected.
    if (!(await selection.selectConnection(connId))) {
      lastClickId = "";
      return;
    }
    // Then out of a forced tab (a database or bookmark row was clicked):
    // that may close a half-edited forward form and asks first. Only after
    // the selection, so Stay there keeps the forced view as it was.
    if (view.editorTabForce !== null && !(await view.forceEditorTab(null))) {
      lastClickId = "";
      return;
    }
    if (!(await treeSessions.release())) {
      lastClickId = "";
      return;
    }
    treeBookmarks.selected = null;
    treeSessions.selected = null;
    dbTabs.treeSelected = null;
    if (connId === lastClickId && now - lastClickAt < 400) {
      lastClickId = "";
      quickConnect(connId, name, hostname);
    } else {
      lastClickId = connId;
      lastClickAt = now;
    }
  }

  // Force-expand while a tag filter narrows the tree: the user wants
  // to see matches, not click through folders. Off when no filter
  // active so the user's collapsed state is preserved.
  const expanded = $derived(
    tagFilter.isFilterActive() || nameFilter.isApplied()
      ? (tagFilter.folderHasMatch(folder.id) && nameFilter.folderHasMatch(folder.id))
      : expandedConnections.isExpanded(folder.id)
  );

  // Lazy-load dynamic entries when a dynamic folder first expands.
  // Subsequent refreshes ride through the backend
  // `dynamic_folder_refreshed` event already wired in App.svelte.
  $effect(() => {
    if (!expanded || !isDynamicFolder) return;
    if (tree.dynamicEntries[folder.id]) return;
    tree.loadDynamicEntries(folder.id);
  });

  // Surface the last refresh error as a toast the first time the
  // user expands a broken dynamic folder. The red dot stays visible
  // afterwards for the click-to-retry path; the toast just makes
  // sure the user doesn't miss the dot when expanding.
  $effect(() => {
    if (!expanded || !isDynamicFolder) return;
    const err = dynamicMeta?.last_error;
    if (!err) {
      // Recovered: a later failure toasts again.
      toastedDynErrors.delete(folder.id);
      return;
    }
    if (toastedDynErrors.get(folder.id) === err) return;
    toastedDynErrors.set(folder.id, err);
    toast.err(`${folder.name}: refresh failed - ${err}`);
  });

  async function retryDynamicRefresh() {
    try {
      await api.dynamicFolderRefreshNow(folder.id);
      toast.ok(`${folder.name}: refresh triggered`);
    } catch (e: any) {
      toast.err(`${folder.name}: ${errMsg(e)}`);
    }
  }

  // Filter visible children + connections by the active tag set.
  // Folders survive iff any descendant connection matches.
  //
  // We read tree.folders / tree.connections explicitly inside the
  // derived bodies. Calling tree.childrenOf(...) alone wasn't enough
  // for Svelte 5 to register the underlying $state arrays as
  // dependencies - after tree.load() reassigned them, the derived
  // sometimes didn't re-run and stale rows lingered until a manual
  // refresh.
  const children = $derived.by(() => {
    void tree.version;
    void nameFilter.query;
    return tree.childrenOf(folder.id).filter(
      (f) => tagFilter.folderHasMatch(f.id) && nameFilter.folderHasMatch(f.id),
    );
  });
  const isDynamicFolder = $derived.by(() => {
    void tree.version;
    return tree.isDynamic(folder.id);
  });
  const dynamicMeta = $derived.by(() => {
    void tree.version;
    return tree.dynamicFolders[folder.id] ?? null;
  });
  const dynamicTooltip = $derived.by(() => {
    if (!dynamicMeta) return "";
    const parts: string[] = [`provider: ${dynamicMeta.provider}`];
    if (dynamicMeta.last_pulled_at) {
      const delta = Math.floor(Date.now() / 1000 - dynamicMeta.last_pulled_at);
      const t = delta < 60 ? `${delta}s`
        : delta < 3600 ? `${Math.floor(delta / 60)}m`
        : `${Math.floor(delta / 3600)}h`;
      parts.push(`refreshed ${t} ago`);
    } else {
      parts.push("never refreshed");
    }
    if (dynamicMeta.last_error) parts.push(`error: ${dynamicMeta.last_error}`);
    return parts.join(" · ");
  });
  // Dynamic folder pseudo-children: { hosts, guests } each a list
  // filtered by name-filter (tag filter doesn't apply to dynamic
  // entries' provider tags - they're a different namespace).
  const dynamicBuckets = $derived.by(() => {
    void tree.version;
    void nameFilter.query;
    void tagFilter.activeFacets;
    void tagFilter.active;
    const entries = tree.dynamicEntries[folder.id] ?? [];
    const q = nameFilter.query.trim().toLowerCase();
    // Tag match included so typing a group name (Ansible) or label
    // (Hetzner) narrows the dynamic entry list under an expanded
    // folder. Without this the filter only looked at name / hostname
    // and tags felt like a dead-end.
    const passes = (e: typeof entries[0]) => {
      if (!tagFilter.dynamicEntryMatches(folder.id, e.external_id)) return false;
      if (!q) return true;
      if (e.name.toLowerCase().includes(q)) return true;
      if (e.hostname.toLowerCase().includes(q)) return true;
      for (const t of e.tags ?? []) {
        if (t.toLowerCase().includes(q)) return true;
      }
      return false;
    };
    // Sort both buckets by name, case-insensitive and numeric-aware so
    // web-2 sorts before web-10. Guests are a single flat alphabetical
    // list regardless of which cluster node hosts them - in a multi-node
    // Proxmox setup you find a VM by its name, not by hunting the node
    // it happens to run on. The provider returns entries in API order
    // (unsorted), so the ordering has to happen here.
    const byName = (a: { name: string }, b: { name: string }) =>
      a.name.localeCompare(b.name, undefined, { numeric: true, sensitivity: "base" });
    return {
      // PVE hypervisor nodes + generic-host entries (Ansible static
      // inventory, future flat sources) share the "hosts" bucket -
      // neither has the hypervisor guest/host distinction the
      // "guests" bucket implies.
      hosts: entries.filter((e) => (e.kind === "host" || e.kind === "server") && passes(e)).sort(byName),
      guests: entries.filter((e) => (e.kind === "guest_vm" || e.kind === "guest_lxc") && passes(e)).sort(byName),
    };
  });
  const conns = $derived.by(() => {
    void tree.version;
    void nameFilter.query;
    return tree.connectionsIn(folder.id).filter(
      (c) => tagFilter.connectionMatches(c.id) && nameFilter.connectionMatches(c.id),
    );
  });

  // Liveness probe: while this folder is expanded, register its connection ids
  // as visible so the store TCP-probes them. The store no-ops when the global
  // setting is off, and the backend returns "unknown" for probe=off folders /
  // jump hosts without a live bastion, so no client-side resolution is needed.
  // $effect cleanup deregisters on collapse / unmount.
  $effect(() => {
    if (!expanded) return;
    const ids = conns.map((c) => c.id);
    for (const id of ids) probeState.register(id);
    return () => { for (const id of ids) probeState.unregister(id); };
  });

  // Dynamic-inventory entries probe through a separate call (folder + entry
  // ids). Register only running entries (a stopped VM has no SSH); the store
  // no-ops unless both the global and the dynamic setting are on.
  $effect(() => {
    if (!expanded) return;
    const keys = [...dynamicBuckets.hosts, ...dynamicBuckets.guests]
      .filter((e) => e.status === "running")
      .map((e) => "dyn:" + e.id);
    for (const k of keys) probeState.registerDynamic(folder.id, k);
    return () => { for (const k of keys) probeState.unregisterDynamic(k); };
  });

  // Live sessions and the focused pane's connection, from one store-level
  // derived for every row (liveTree).
  const liveConnIds = $derived(liveTree.ids);
  // Connected since, whichever way: the mark of the failed try goes. One that
  // was connected all along (a second terminal failed) keeps it.
  let errWasLive = false;
  $effect(() => {
    if (!connectErrId) return;
    const live = liveConnIds.has(connectErrId);
    if (live && !errWasLive) {
      connectErrId = null;
      connectErr = null;
    }
    errWasLive = live;
  });
  const activeConnId = $derived(liveTree.activeConnId);
  // How many live connections live in this folder's subtree, for the
  // folder-row badge.
  const liveInSubtree = $derived(liveTree.inFolder(folder.id));
  const folderColor = $derived(tree.resolveColorForFolder(folder.id));

  // On mobile a plain tap on a folder row toggles its expansion - the
  // chevron alone is a tiny touch target and double-click is awkward on a
  // phone. Modifier taps (rare on mobile but possible with a keyboard) still
  // fall through to range/multi select. Desktop keeps single-click = select,
  // double-click = expand. The chevron's own onclick handles both platforms.
  function onFolderRowClick(e: MouseEvent) {
    if (isMobile && !e.shiftKey && !e.ctrlKey && !e.metaKey) {
      // Toggle expansion in place only. Selecting the folder would flip
      // mobileShowDetail and navigate to the folder's settings pane, hiding
      // the tree the user just expanded. Folder settings stay reachable via
      // the long-press context menu (Rename / etc).
      lastMouseMods = { ctrl: false, meta: false, shift: false };
      expandedConnections.toggle(folder.id);
      return;
    }
    selectFolder(e);
  }

  function selectFolder(e?: MouseEvent) {
    const shift = (e?.shiftKey ?? false) || lastMouseMods.shift;
    const ctrl  = (e?.ctrlKey  ?? false) || lastMouseMods.ctrl;
    const meta  = (e?.metaKey  ?? false) || lastMouseMods.meta;
    lastMouseMods = { ctrl: false, meta: false, shift: false };
    if (shift) {
      selection.rangeFolder(
        folder.id,
        tree.flatVisibleFolderIds(
          (fid) => tagFilter.folderHasMatch(fid) && nameFilter.folderHasMatch(fid),
        ),
      );
      return;
    }
    if (ctrl || meta) {
      selection.toggleFolder(folder.id);
      return;
    }
    selection.selectFolderById(folder.id);
  }

  // Run command and the Fleet tools as menu entries. Compare needs two hosts, so it only appears from there on.
  function fleetItems(hostIds: string[], label: string, folderId?: string, folderIds?: string[]) {
    if (hostIds.length === 0) return [];
    const open = (tool: FleetTool) => () => fleet.show({ tool, ids: hostIds, label, folderId, folderIds });
    return [
      { label: "Run command…", iconComponent: IconAction, onSelect: open("run") },
      ...(hostIds.length >= 2 || folderId ? [{ label: "Check all logins…", iconComponent: IconKeyRoundFleet, onSelect: open("logins") }] : []),
      { label: "Gather facts…", iconComponent: IconTable, onSelect: open("facts") },
      { label: "Check TLS certificates…", iconComponent: IconShieldCheck, onSelect: open("tls") },
      ...(hostIds.length >= 2 ? [{ label: "Compare file…", iconComponent: IconCompare, onSelect: open("compare") }] : []),
      { label: "Download files…", iconComponent: IconDownload, onSelect: open("download") },
      { label: "Upload file…", iconComponent: IconUpload, onSelect: open("upload") },
      { label: "Copy SSH key…", iconComponent: IconKeyRoundFleet, onSelect: open("copykey") },
    ];
  }

  // Fleet items for folders. A dynamic subfolder nobody expanded has no
  // entries in the tree yet, so the host list is built on select, after
  // loading them - otherwise those hosts were silently left out.
  function folderFleetItems(folderIds: string[], label: string, folderId?: string) {
    const known = [...new Set(folderIds.flatMap((fid) => folderHostIds(fid)))];
    const pending = folderIds.some((fid) => unloadedDynamicUnder(fid).length > 0);
    if (!pending) return fleetItems(known, label, folderId, folderIds);
    const open = (tool: FleetTool) => async () => {
      let ids: string[];
      try { ids = await folderHostIdsLoaded(folderIds); }
      catch (e) { toast.err(errMsg(e)); return; }
      if (ids.length === 0) { toast.info(`No SSH hosts in ${label}`); return; }
      if (tool === "compare" && ids.length < 2) { toast.info(`Compare needs two hosts; ${label} has one`); return; }
      fleet.show({ tool, ids, label, folderId, folderIds });
    };
    return [
      { label: "Run command…", iconComponent: IconAction, onSelect: open("run") },
      { label: "Check all logins…", iconComponent: IconKeyRoundFleet, onSelect: open("logins") },
      { label: "Gather facts…", iconComponent: IconTable, onSelect: open("facts") },
      { label: "Check TLS certificates…", iconComponent: IconShieldCheck, onSelect: open("tls") },
      { label: "Compare file…", iconComponent: IconCompare, onSelect: open("compare") },
      { label: "Download files…", iconComponent: IconDownload, onSelect: open("download") },
      { label: "Upload file…", iconComponent: IconUpload, onSelect: open("upload") },
      { label: "Copy SSH key…", iconComponent: IconKeyRoundFleet, onSelect: open("copykey") },
    ];
  }

  // Jump host marks (Settings -> Appearance). A bastion shows how many
  // things jump through it; "routed" marks only a chain set on the
  // connection itself - an inherited folder chain would mark every row.
  function bastionMark(key: string): { count: number; title: string } | null {
    if (appPrefs.jumpMarks === "off") return null;
    const who = tree.bastionMap.get(key);
    if (!who?.length) return null;
    const shown = who.slice(0, 8).map((w) => w.label).join("\n") + (who.length > 8 ? `\n... and ${who.length - 8} more` : "");
    return { count: who.length, title: `Jump host for:\n${shown}` };
  }
  function routedMark(conn: { overrides?: { jump_host?: any } | null }): string | null {
    if (appPrefs.jumpMarks !== "routed") return null;
    const jh = conn.overrides?.jump_host;
    if (jh?.kind !== "chain") return null;
    const hops = jumpChainHostnames(jh.chain);
    return hops.length ? `Through ${hops.join(" -> ")}` : null;
  }

  // Signs in differently from what its folder says.
  function loginMark(conn: { id: string; overrides?: LoginValues | null; password_vault_key?: string | null; protocol?: string }): string | null {
    if (!appPrefs.loginMarks || (conn.protocol || "ssh") !== "ssh") return null;
    const own = conn.overrides ?? {};
    if (!own.username && own.auth_ref == null && !own.port && !conn.password_vault_key) return null;
    const above = (k: keyof LoginValues) => tree.inheritedFieldForConnection(conn.id, k).value as any;
    const lines = ownLogin(own, { username: above("username"), auth_ref: above("auth_ref"), port: above("port") }, !!conn.password_vault_key,
      (id) => credentials.byId(id)?.name ?? "a credential");
    return lines.join("\n") || null;
  }

  // A folder that sets its own jump chain (what its contents inherit), or
  // an inventory folder with a bastion route. Shown in both mark modes:
  // one mark per folder says where the chains come from.
  function folderJumpMark(): string | null {
    if (appPrefs.jumpMarks === "off") return null;
    const jh = folder.settings?.jump_host;
    if (jh?.kind === "chain") {
      const hops = jumpChainHostnames(jh.chain);
      if (hops.length) return `Everything in this folder connects through ${hops.join(" -> ")}`;
    }
    const cfg = tree.dynamicFolders[folder.id]?.config;
    const b = cfg?.bastion_name || cfg?.bastion_external_id;
    if (b) return `Hosts without a public address connect through ${b}`;
    return null;
  }

  // "cert 9d" next to a host whose last TLS check found under 14 days left.
  function certBadge(id: string): { text: string; title: string; bad: boolean } | null {
    const d = fleet.daysLeft(id);
    if (d === null || d >= TLS_WARN_DAYS) return null;
    const checked = new Date(fleet.tls[id].at).toLocaleDateString();
    return {
      text: d < 0 ? "cert expired" : `cert ${d}d`,
      title: `TLS certificate ${d < 0 ? `expired ${-d} days ago` : `expires in ${d} days`} (last checked ${checked})`,
      bad: d < 7,
    };
  }

  // Writers of a catalog folder: create in it and delete it, for everyone.
  function catalogWriterItems(catalogId: string) {
    const fail = (what: string) => (err: unknown) => toast.err(`${what}: ${errMsg(err)}`, 8000);
    return [
      { label: "New subfolder in the catalog…", iconComponent: IconFolderPlus, onSelect: async () => {
        const name = (await showPrompt(`New folder in "${folder.name}" (everyone with access sees it)`))?.trim();
        if (!name) return;
        api.catalogCreate({ catalog_id: catalogId, kind: "folders", parent_id: folder.id, form: { name } }).then(() => tree.load()).catch(fail("New folder"));
      } },
      { label: "New connection in the catalog…", iconComponent: IconHost, onSelect: async () => {
        const name = (await showPrompt(`New connection in "${folder.name}" (everyone with access sees it): name`))?.trim();
        if (!name) return;
        const typed = (await showPrompt(`Hostname or IP address of "${name}" (add :port when it is not 22)`))?.trim();
        if (!typed) return;
        const { host: hostname, port, user } = splitHostInput(typed);
        const settings = { ...(port !== undefined ? { port } : {}), ...(user !== undefined ? { username: user } : {}) };
        try {
          const id = await api.catalogCreate({ catalog_id: catalogId, kind: "connections", parent_id: folder.id, form: { name, hostname, settings } });
          await tree.load();
          // What is filled in next belongs to the record, not to My settings.
          if (id) catalogs.openRecordFor = id;
          if (id) await selection.selectConnection(id);
        } catch (err) {
          fail("New connection")(err);
        }
      } },
      { label: "Delete for everyone…", iconComponent: IconTrash, danger: true, onSelect: async () => {
        const n = tree.connections.filter((c) => c.folder_id && (c.folder_id === folder.id || isUnder(c.folder_id, folder.id))).length;
        const ok = await showConfirm({ title: "Delete for everyone", message: `Delete "${folder.name}"${n ? ` with ${n} connection${n === 1 ? "" : "s"}` : ""} from the catalog? It goes for everyone with access, with everything in it, and your own settings on it go too.`, okLabel: "Delete for everyone", danger: true });
        if (!ok) return;
        api.catalogDelete("folders", folder.id, true).then(() => tree.load()).catch(fail("Delete"));
      } },
    ];
  }
  function isUnder(fid: string, ancestor: string): boolean {
    for (let f = tree.folderById(fid), d = 0; f && d < 64; d++) {
      if (f.parent_id === ancestor) return true;
      f = f.parent_id ? tree.folderById(f.parent_id) : null;
    }
    return false;
  }

  // Disable / Enable for folders: the flag covers everything under them.
  function folderDisableItem(ids: string[], single: boolean) {
    const allOff = ids.every((id) => tree.isFolderDisabled(id));
    return {
      label: allOff
        ? (single ? "Enable folder" : `Enable ${ids.length} folders`)
        : (single ? "Disable folder" : `Disable ${ids.length} folders`),
      iconComponent: allOff ? IconEnable : IconDisable,
      onSelect: () => connectionActions.setFoldersDisabled(ids, !allOff),
    };
  }

  async function openFolderMenu(e: MouseEvent) {
    // Desktop right-click selects the row first (both panes are visible, so
    // selecting is harmless and lets the menu act on the multi-selection).
    // On mobile, selecting flips mobileShowDetail and navigates to the
    // folder settings pane - so a long-press would pop the menu AND slide
    // away the tree underneath it. Skip the auto-select on mobile and act on
    // this single folder; "Folder settings" below is the deliberate path in.
    e.preventDefault();
    if (!isMobile && !selection.isFolderSelected(folder.id)) {
      if (!(await selection.selectFolderById(folder.id))) return;
    }
    if (folder.catalog_id) {
      const cat = catalogs.byId(folder.catalog_id);
      contextMenu.show(e, [
        ...(folder.catalog_state === "removed" ? removedItems("folders", folder.id, folder.name) : []),
        ...(catRoot && !isMobile && (catRoot.state === "no_login" || catRoot.state === "signed_out")
          ? [{ label: "Sign in", iconComponent: IconKey, onSelect: () => { api.catalogSignIn(catRoot!.id).catch((err) => toast.err("Sign in: " + errMsg(err), 8000)); } }] : []),
        ...(catRoot && catRoot.state !== "no_login" && catRoot.state !== "signed_out" && catRoot.state !== "locked"
          ? [{ label: "Sync now", iconComponent: IconRefresh, onSelect: () => { syncCatalogWithTakeover(catRoot!.id).catch((err) => toast.err("Sync: " + errMsg(err), 8000)); } }] : []),
        ...(folder.remote_uuid && folder.catalog_state !== "removed" ? [{ label: "Copy to my connections…", iconComponent: IconCopy, onSelect: () => catalogLocal.startCopy("folders", folder.id, folder.name) }] : []),
        ...(folder.remote_uuid && folder.catalog_id ? [{ label: "Hide in my tree", iconComponent: IconEyeOff, onSelect: async () => {
          await catalogVisibility.set(folder.catalog_id!, folder.remote_uuid!, true);
          await tree.load();
          toast.push("info", `${folder.name} hidden from your tree - click to show hidden folders`, 8000, () => catalogs.open(folder.catalog_id!));
        } }] : []),
        ...(cat && folder.catalog_writable && !isMobile && folder.remote_uuid && folder.catalog_state !== "removed" ? catalogWriterItems(cat.id) : []),
        folderDisableItem([folder.id], true),
        ...(!folder.remote_uuid ? [{ label: "Move to folder…", iconComponent: IconMoveToFolder, onSelect: () => connectionActions.openMoveTo([], [folder.id]) }] : []),
        ...(cat ? [{ label: "Placeholders…", iconComponent: IconKey, onSelect: () => catalogs.open(cat.id, "slots") },
          { label: "Catalog settings…", iconComponent: IconSettings, onSelect: () => catalogs.open(cat.id) }] : []),
      ]);
      return;
    }
    const ids = isMobile && !selection.isFolderSelected(folder.id)
      ? [folder.id]
      : selection.selectedFolderIds();
    const single = ids.length === 1;
    const isDyn = tree.isDynamic(folder.id);
    contextMenu.show(e, [
      ...(isMobile && single ? [
        { label: "Folder settings…", iconComponent: IconSettings, onSelect: () => selection.selectFolderById(folder.id) },
      ] : []),
      ...(single && !isDyn ? [
        { label: "New subfolder…",       iconComponent: IconFolderPlus, onSelect: () => connectionActions.addSubfolderUnder(folder.id) },
        { label: "New connection here…", iconComponent: IconHost, onSelect: () => connectionActions.addConnectionUnder(folder.id) },
        { label: "New local shell here…", iconComponent: IconTerminal, onSelect: () => connectionActions.addLocalConnectionUnder(folder.id) },
        { label: "New web bookmark here…", iconComponent: IconGlobe, onSelect: () => connectionActions.addWebConnectionUnder(folder.id) },
        { label: "New dynamic subfolder…", iconComponent: IconRefresh, onSelect: () => dynEditor.showNew(folder.id) },
        { label: "Rename…",              iconComponent: IconPencil, onSelect: () => connectionActions.renameFolder(folder.id) },
      ] : []),
      ...(single && isDyn ? [
        ...(isSshConfigFolder(folder.id) && !isMobile ? [{ label: "Add host…", iconComponent: IconHost, onSelect: () => sshHostModal.add(folder.id) }] : []),
        { label: "Refresh now",            iconComponent: IconRefresh, onSelect: () => api.dynamicFolderRefreshNow(folder.id).catch(console.warn) },
        { label: "Edit dynamic config…",   iconComponent: IconSettings, onSelect: () => dynEditor.showEdit(folder.id) },
        { label: "Rename…",                iconComponent: IconPencil, onSelect: () => connectionActions.renameFolder(folder.id) },
      ] : []),
      ...folderFleetItems(
        ids,
        single ? (tree.folderById(folder.id)?.name ?? "folder") : `${ids.length} folders`,
        single ? folder.id : undefined,
      ),
      folderDisableItem(ids, single),
      {
        label: single ? "Move to folder…" : `Move ${ids.length} folders to…`,
        iconComponent: IconMoveToFolder,
        onSelect: () => connectionActions.openMoveTo([], ids),
      },
      {
        label: single
          ? `Export folder…`
          : `Export ${ids.length} folders…`,
        iconComponent: IconDownload,
        onSelect: () => {
          const baseName = single
            ? (tree.folderById(folder.id)?.name ?? "folder")
            : `${ids.length}-folders`;
          exportModal.showFolders(
            ids,
            baseName.replace(/[^a-z0-9._-]+/gi, "-"),
          );
        },
      },
      ...(single && !isDyn && !isMobile ? [{
        label: "Publish to catalog…",
        iconComponent: IconUsers,
        onSelect: () => publishModal.show(folder.id, folder.name),
      }] : []),
      {
        label: single ? "Delete folder" : `Delete ${ids.length} folders`,
        iconComponent: IconTrash,
        danger: true,
        onSelect: () => connectionActions.openDeleteFolders(ids),
      },
    ]);
  }

  async function openConnMenu(e: MouseEvent, conn: { id: string; name: string; hostname: string }) {
    // The menu acts on the selection: wait for it (an unsaved prompt may
    // stand in between), and keep the browser's own menu away meanwhile.
    e.preventDefault();
    if (!selection.isConnectionSelected(conn.id) && !(await selection.selectConnection(conn.id))) return;
    const ids = selection.selectedConnectionIds();
    const allFav = ids.every((id) => tree.connectionById(id)?.favorite);
    const allTunnels = ids.every((id) => tunnels.isTunnel(id));
    const allOff = ids.every((id) => tree.isConnectionDisabled(id));
    const anyCatalog = ids.some((id) => !!tree.connectionById(id)?.catalog_id);
    const one = ids.length === 1 ? tree.connectionById(ids[0]) : undefined;
    // Export leaves catalog rows out, so it is not offered on them either.
    const catalogOwned = new Set(["Move to folder…", "Delete connection", "Export…"]);
    // "Delete for everyone" is the catalog's own entry: the prefix rule
    // below is for the local Move / Delete / Export entries only.
    const keep = (it: { label: string }) => !anyCatalog || it.label === "Delete for everyone…" || !(catalogOwned.has(it.label) || it.label.startsWith("Move ") || it.label.startsWith("Delete ") || it.label.startsWith("Export "));
    const oneParent = one?.folder_id ? tree.folderById(one.folder_id) : undefined;
    const canDeleteForAll = !!one?.catalog_id && !!one.remote_uuid && one.catalog_state !== "removed" && !!oneParent?.catalog_writable && !isMobile;
    contextMenu.show(e, [
      ...(one?.catalog_state === "removed" ? removedItems("connections", one.id, one.name) : []),
      ...(canDeleteForAll && one ? [{ label: "Delete for everyone…", iconComponent: IconTrash, danger: true, onSelect: async () => {
        const ok = await showConfirm({ title: "Delete for everyone", message: `Delete "${one.name}" from the catalog? It goes for everyone with access, with its forwards, and your own settings on it go too.`, okLabel: "Delete for everyone", danger: true });
        if (!ok) return;
        api.catalogDelete("connections", one.id, false).then(() => tree.load()).catch((err) => toast.err("Delete: " + errMsg(err), 8000));
      } }] : []),
      ...(canDeleteForAll && one ? [{ label: "Duplicate in the catalog…", iconComponent: IconCopy, onSelect: async () => {
        const name = (await showPrompt(`Duplicate "${one.name}" in the catalog (same settings, placeholders and forwards, for everyone with access): name`, one.name + " copy"))?.trim();
        if (!name) return;
        const hostname = (await showPrompt(`Hostname or IP address of "${name}"`, one.hostname))?.trim();
        if (!hostname) return;
        try {
          const r = await api.catalogDuplicate(one.id, name, hostname);
          await tree.load();
          if (r.warning) toast.info(`${name} duplicated, but ${r.warning}`, 10000);
          if (r.id) await selection.selectConnection(r.id);
        } catch (err) {
          toast.err("Duplicate: " + errMsg(err), 8000);
        }
      } }] : []),
      ...(one?.catalog_id && one.remote_uuid && one.catalog_state !== "removed" ? [{ label: "Copy to my connections…", iconComponent: IconCopy, onSelect: () => catalogLocal.startCopy("connections", one.id, one.name) }] : []),
      ...(one && !one.catalog_id && one.protocol !== "local" && !isMobile && catalogs.list.length > 0 ? [{ label: "Publish to catalog…", iconComponent: IconUsers, onSelect: () => publishModal.showConnection(one.id, one.name) }] : []),
      ...connectionActions.tunnelMenuItems(ids),
      ...(allTunnels || allOff ? [] : [{
        label: ids.length > 1 ? `Connect all (${ids.length})` : "Connect",
        iconComponent: IconPlay,
        onSelect: () => connectionActions.connectMany(ids),
      }]),
      ...(ids.length === 1 ? [{
        label: "Open in external terminal",
        iconComponent: IconExternalLink,
        onSelect: () => connectionActions.launchExternal(ids[0]),
      }] : []),
      ...connectionActions.serviceMenuItems(ids),
      {
        label: allOff
          ? (ids.length > 1 ? `Enable ${ids.length} connections` : "Enable")
          : (ids.length > 1 ? `Disable ${ids.length} connections` : "Disable"),
        iconComponent: allOff ? IconEnable : IconDisable,
        onSelect: () => connectionActions.setDisabled(ids, !allOff),
      },
      {
        label: allFav
          ? (ids.length > 1 ? "Remove from favourites" : "Remove favourite")
          : (ids.length > 1 ? "Mark as favourites" : "Mark as favourite"),
        iconComponent: IconStar,
        onSelect: () => connectionActions.toggleFavorites(ids),
      },
      ...(ids.length === 1 ? [{
        label: "Clone connection",
        iconComponent: IconCopy,
        onSelect: () => connectionActions.cloneConnection(ids[0]),
      }] : []),
      ...(() => {
        // Inventory hosts selected alongside count too (mixed selection).
        const hosts = selection.fleetHostIds();
        const mixed = hosts.length !== ids.length || hosts.some((h) => h.startsWith("dyn:"));
        return fleetItems(
          hosts,
          hosts.length === 1 ? (tree.connectionById(ids[0])?.name ?? "host")
            : mixed ? `${hosts.length} selected hosts` : `${ids.length} selected connections`,
        );
      })(),
      {
        label: ids.length > 1 ? `Export ${ids.length}…` : "Export…",
        iconComponent: IconDownload,
        onSelect: () => {
          const name = ids.length === 1
            ? (tree.connectionById(ids[0])?.name ?? "connection")
            : `${ids.length}-connections`;
          exportModal.show(ids, name.replace(/[^a-z0-9._-]+/gi, "-"));
        },
      },
      {
        label: ids.length > 1 ? `Move ${ids.length} connections to…` : "Move to folder…",
        iconComponent: IconMoveToFolder,
        onSelect: () => connectionActions.openMoveTo(ids, []),
      },
      {
        label: ids.length > 1 ? `Delete ${ids.length} connections` : "Delete connection",
        iconComponent: IconTrash,
        danger: true,
        onSelect: () => connectionActions.openDeleteConnections(ids),
      },
    ].filter(keep));
  }
  // Right-click on a dynamic (inventory) host: connect and the fleet tools,
  // acting on the dynamic multi-selection like the saved-connection menu
  // does on its own. Fleet tools take dynamic hosts as "dyn:<entryId>".
  async function openDynMenu(e: MouseEvent, folderId: string, entry: { id: string; name: string; hostname: string; status: string; external_id?: string; raw?: any }) {
    e.stopPropagation();
    // The menu acts on the selection: wait for it (an unsaved prompt may
    // stand in between), and keep the browser's own menu away meanwhile.
    e.preventDefault();
    if (!selection.isDynamicEntrySelected(folderId, entry.id) && !(await selection.selectDynamicEntry(folderId, entry.id))) return;
    const sel = selection.selectedDynamicEntries();
    const one = sel.length <= 1;
    const targets = one ? [{ folderId, entryId: entry.id }] : sel;
    // A host disabled through its folder is enabled on the folder, not
    // here: the toggle acts on the hosts in enabled folders only, and stays
    // while there is one.
    const hostTargets = targets.filter((t) => !tree.isFolderDisabled(t.folderId));
    const ownOff = hostTargets.length > 0 && hostTargets.every((t) => tree.isDynamicEntryOwnDisabled(t.entryId));
    // Connect stays while any target can be opened; connectDynamicMany
    // skips and reports the disabled ones.
    const allOff = targets.every((t) => tree.isDynamicEntryDisabled(t.folderId, t.entryId));
    contextMenu.show(e, [
      ...(allOff ? [] : [{
        label: one ? "Connect" : `Connect all (${sel.length})`,
        iconComponent: IconPlay,
        onSelect: () => (one ? connectDynamic(folderId, entry) : connectionActions.connectDynamicMany(sel)),
      }]),
      ...(hostTargets.length === 0 ? [] : [{
        label: ownOff ? (one ? "Enable" : `Enable ${hostTargets.length} hosts`) : (one ? "Disable" : `Disable ${hostTargets.length} hosts`),
        iconComponent: ownOff ? IconEnable : IconDisable,
        onSelect: () => connectionActions.setDynamicDisabled(hostTargets, !ownOff),
      }]),
      ...(() => {
        const hosts = selection.fleetHostIds();
        return fleetItems(hosts, hosts.length === 1 ? entry.name : `${hosts.length} selected hosts`);
      })(),
      ...(one && !allOff && entry.hostname ? [{
        label: "New session…",
        iconComponent: IconTerminal,
        onSelect: () => void treeSessions.create("dyn:" + entry.id),
      }] : []),
      ...(one && !allOff && entry.hostname ? [{
        label: "Check connection…",
        iconComponent: IconActivity,
        onSelect: () => void connectionCheck.open("dyn:" + entry.id),
      }] : []),
      ...(one && entry.hostname ? [{
        label: "Copy address",
        iconComponent: IconCopy,
        onSelect: () => navigator.clipboard.writeText(entry.hostname).catch(console.warn),
      }] : []),
      ...(one && !isMobile ? [{
        label: "Save as connection…",
        iconComponent: IconSave,
        onSelect: () => catalogLocal.startDynSave("dyn:" + entry.id, entry.name),
      }] : []),
      ...(one && entry.external_id ? [{
        label: "Link to connection…",
        iconComponent: IconLink,
        onSelect: () => linkModal.open({ folderId, entryId: entry.id, name: entry.name, hostname: entry.hostname }),
      }] : []),
      ...(one && !isMobile && ownSshHost(entry) ? [
        { label: "Edit in the ssh config…", iconComponent: IconPencil, onSelect: () => sshHostModal.edit(folderId, entry.name) },
        { label: "Remove from the ssh config…", iconComponent: IconTrash, danger: true, onSelect: () => void sshHostModal.remove(folderId, entry) },
      ] : []),
    ]);
  }

  function toggle(e: Event) {
    e.stopPropagation();
    expandedConnections.toggle(folder.id);
  }
  // ----- Inline rename (F2 from the sidebar puts a row into this mode) -----
  //
  // Both row templates turn `draggable` OFF while their rename input is
  // open. A draggable ancestor wins over text selection inside it, so
  // pressing and dragging across the field starts a row drag (and, on a
  // cloned connection, offers to move "Copy of ..." somewhere) instead
  // of selecting the text to overwrite. stopPropagation on mousedown
  // does not fix it: the drag comes from the ancestor's own draggable
  // attribute, not from an event bubbling up to it.

  // Guards the commit so blur-after-Enter and blur-after-Escape cannot fire a
  // second save. The input is removed from the DOM by the rename ending,
  // which itself triggers blur.
  let renameDone = false;

  async function commitRename(kind: "connection" | "folder", id: string, was: string, next: string) {
    if (renameDone) return;
    renameDone = true;
    const name = next.trim();
    // An unchanged or emptied name is a cancel, not an error: the user
    // pressed Enter on a field they did not mean to change.
    if (!name || name === was) {
      renameState.end();
      return;
    }
    try {
      if (kind === "connection") {
        await api.connectionsUpdate({ id, name });
      } else {
        await api.foldersUpdate({ id, name });
      }
      await tree.load();
    } catch (e) {
      toast.push("err", errMsg(e));
    } finally {
      renameState.end();
    }
  }

  // Focus and pre-select the name so typing replaces it, which is what F2
  // does everywhere else. Runs on mount of the input via {@attach}-style
  // action rather than an effect, so it fires exactly once per rename.
  function renameInput(node: HTMLInputElement) {
    renameDone = false;
    node.focus();
    node.select();
  }

  function onRowKey(e: KeyboardEvent) {
    if (e.key === "Enter" || e.key === " ") {
      e.preventDefault();
      selectFolder();
    } else if (e.key === "ArrowRight") {
      expandedConnections.set(folder.id, true);
    } else if (e.key === "ArrowLeft") {
      expandedConnections.set(folder.id, false);
    }
  }
  const isSelected = $derived(selection.isFolderSelected(folder.id));
  const isAnchorFolder = $derived(
    selection.current.kind === "folder" && selection.current.id === folder.id
  );
  const dynEntryCount = $derived.by(() => {
    void tree.version;
    return (tree.dynamicEntries[folder.id] ?? []).length;
  });
  const hasChildren = $derived(
    children.length + conns.length > 0
    || (isDynamicFolder && (dynEntryCount > 0 || !tree.dynamicEntries[folder.id]))
  );

  // ---------- drag & drop reorganization ----------
  //
  // Tree DnD operates alongside the existing drag-into-pane workflow (which
  // sets drag.connectionId/tabId on dragstart). We don't add a separate
  // store; we just intercept dragover/drop on tree rows.
  //
  // Source kind is inferred from the drag store: connectionId set =
  // dragging a connection; folderId set = dragging a folder.

  function currentSource(): { kind: DragKind; id: string } | null {
    if (drag.connectionId) return { kind: "connection", id: drag.connectionId };
    if (drag.folderId)     return { kind: "folder",     id: drag.folderId };
    return null;
  }

  function handleFolderDragOver(e: DragEvent, rowEl: HTMLElement) {
    const src = currentSource();
    if (!src) return; // not a tree drag (could be tab→pane, ignore)
    const intent = computeIntent(e, rowEl, true);
    if (isInvalidDrop(src.kind, src.id, "folder", folder.id, intent)) {
      drag.hoverTree(null, null, null);
      return;
    }
    e.preventDefault();          // accept the drop
    e.dataTransfer!.dropEffect = "move";
    drag.hoverTree("folder", folder.id, intent);
  }

  function handleConnDragOver(e: DragEvent, rowEl: HTMLElement, connId: string) {
    const src = currentSource();
    if (!src) return;
    const intent = computeIntent(e, rowEl, false);
    if (isInvalidDrop(src.kind, src.id, "connection", connId, intent)) {
      drag.hoverTree(null, null, null);
      return;
    }
    e.preventDefault();
    e.dataTransfer!.dropEffect = "move";
    drag.hoverTree("connection", connId, intent);
  }

  // When the dragged set contains more than one item, applyMultiDrop
  // collapses every intent to "into target's parent folder" - reorder
  // semantics for multi would be ambiguous and rarely useful.
  function isMultiDrag(): boolean {
    return drag.multiConnIds.length + drag.multiFolderIds.length > 1;
  }

  async function handleFolderDrop(e: DragEvent) {
    const src = currentSource();
    if (!src) return;
    e.preventDefault();
    e.stopPropagation();
    if (isMultiDrag()) {
      // Snapshot the ids before drag.end() - it clears the buckets.
      const conns = drag.multiConnIds.slice();
      const folders = drag.multiFolderIds.slice();
      drag.end();
      try {
        await applyMultiDrop(conns, folders, "folder", folder.id);
      } catch (err) {
        console.error("multi tree drop failed", err);
      }
      return;
    }
    // Compute intent fresh from the drop event - don't rely on overTreeIntent
    // which may have been cleared by a dragleave racing the drop.
    const intent = computeIntent(e, e.currentTarget as HTMLElement, true);
    if (isInvalidDrop(src.kind, src.id, "folder", folder.id, intent)) return;
    drag.end();
    const cat = catalogDropKind(src.kind, src.id, "folder", folder.id, intent);
    if (cat === "move") {
      api.catalogMove(src.kind === "folder" ? "folders" : "connections", src.id, folder.id)
        .then(() => tree.load())
        .catch((err) => toast.err("Move: " + errMsg(err), 8000));
      return;
    }
    if (cat === "publish") {
      if (src.kind === "connection") {
        publishModal.showConnection(src.id, tree.connectionById(src.id)?.name ?? "connection", folder.remote_uuid ?? "", folder.catalog_id ?? "");
        return;
      }
      const f = tree.folderById(src.id);
      publishModal.show(src.id, f?.name ?? "folder", folder.remote_uuid ?? "", folder.catalog_id ?? "");
      return;
    }
    try {
      await applyDrop(src.kind, src.id, "folder", folder.id, intent);
    } catch (err) {
      console.error("tree drop failed", err);
    }
  }

  async function handleConnDrop(e: DragEvent, connId: string) {
    const src = currentSource();
    if (!src) return;
    e.preventDefault();
    e.stopPropagation();
    if (isMultiDrag()) {
      const conns = drag.multiConnIds.slice();
      const folders = drag.multiFolderIds.slice();
      drag.end();
      try {
        await applyMultiDrop(conns, folders, "connection", connId);
      } catch (err) {
        console.error("multi tree drop failed", err);
      }
      return;
    }
    const intent = computeIntent(e, e.currentTarget as HTMLElement, false);
    if (isInvalidDrop(src.kind, src.id, "connection", connId, intent)) return;
    drag.end();
    try {
      await applyDrop(src.kind, src.id, "connection", connId, intent);
    } catch (err) {
      console.error("tree drop failed", err);
    }
  }

  function indicatorClass(
    kind: "folder" | "connection",
    id: string
  ): string {
    if (drag.overTreeKind === kind && drag.overTreeId === id) {
      return "drop-" + (drag.overTreeIntent ?? "");
    }
    return "";
  }
</script>

<div class="node">
  <div
    class="row {indicatorClass('folder', folder.id)}"
    class:selected={isSelected}
    class:anchor={isAnchorFolder && isSelected}
    class:tagged={!!folderColor}
    class:tag-bg={!!folderColor && appPrefs.tagBackground}
    style="--depth: {depth}; --tag-color: {folderColor};"
    role="treeitem"
    tabindex="0"
    aria-expanded={expanded}
    aria-selected={isSelected}
    data-kind="folder"
    data-id={folder.id}
    class:skeleton={folder.catalog_skeleton}
    class:disabled={tree.isFolderDisabled(folder.id)}
    draggable={(!isCatalogRow || (!folder.remote_uuid && !isMobile) || catalogMovable(folder, !!folder.catalog_writable)) && !renameState.editing("folder", folder.id)}
    onmousedown={recordMods}
    onclick={(e) => onFolderRowClick(e)}
    ondblclick={toggle}
    oncontextmenu={openFolderMenu}
    onkeydown={onRowKey}
    ondragstart={(e) => {
      // If the user grabbed a folder that's part of the current multi-
      // folder selection, drag the whole set; otherwise normal single-
      // drag. The single folderId is still set so existing validity /
      // hover code sees a grab.
      const inMulti = selection.isFolderSelected(folder.id) && selection.folderMultiCount() > 1;
      if (inMulti) {
        const ids = selection.selectedFolderIds();
        drag.startFolder(folder.id, ids);
        setMultiDragImage(e.dataTransfer, ids.length, ids.length === 1 ? "folder" : "folders");
      } else {
        drag.startFolder(folder.id);
      }
      e.dataTransfer!.effectAllowed = "move";
      e.stopPropagation();
    }}
    ondragend={() => drag.end()}
    ondragover={(e) => handleFolderDragOver(e, e.currentTarget as HTMLElement)}
    ondragleave={(e) => {
      // Ignore dragleave that fires when entering a child element of this row.
      if ((e.currentTarget as HTMLElement).contains(e.relatedTarget as Node)) return;
      if (drag.overTreeKind === "folder" && drag.overTreeId === folder.id) {
        drag.hoverTree(null, null, null);
      }
    }}
    ondrop={handleFolderDrop}
  >
    <span
      class="chev"
      role="button"
      tabindex="-1"
      aria-label={expanded ? "collapse" : "expand"}
      onclick={toggle}
      onkeydown={(e) => {
        if (e.key === "Enter" || e.key === " ") {
          e.preventDefault();
          toggle(e);
        }
      }}
    >
      {#if hasChildren}
        {expanded ? "▾" : "▸"}
      {:else}
        &nbsp;
      {/if}
    </span>
    <span class="icon" class:dyn-icon={isDynamicFolder}><Icon imageId={folder.icon_image_id} iconName={folder.icon_name} iconColor={folder.icon_color} size={14}>
      {#if isDynamicFolder}
        <IconGlobe size={14} />
      {:else if catRoot}
        <IconUsers size={14} />
      {:else}
        <IconFolder size={14} />
      {/if}
    </Icon></span>
    {#if renameState.editing("folder", folder.id)}
      <!-- svelte-ignore a11y_autofocus -->
      <input
        class="rename"
        value={folder.name}
        use:renameInput
        onclick={(e) => e.stopPropagation()}
        onkeydown={(e) => {
          e.stopPropagation();
          if (e.key === "Enter") {
            e.preventDefault();
            commitRename("folder", folder.id, folder.name, e.currentTarget.value);
          } else if (e.key === "Escape") {
            e.preventDefault();
            renameDone = true;
            renameState.end();
          }
        }}
        onblur={(e) => commitRename("folder", folder.id, folder.name, e.currentTarget.value)}
      />
    {:else}
      <span
        class="name"
        class:has-live={liveInSubtree > 0}
        class:dyn-name={isDynamicFolder}
        title={isDynamicFolder ? dynamicTooltip : ""}
      >{folder.name}</span>
    {/if}
    {#if isDynamicFolder && dynamicMeta?.last_error}
      <button
        class="dyn-err-dot"
        title={`Refresh error - click to retry. ${dynamicMeta.last_error}`}
        onclick={(e) => { e.stopPropagation(); retryDynamicRefresh(); }}
      >!</button>
    {/if}
    {#if folderJumpMark()}
      <span class="jump-mark routed folder-jump" title={folderJumpMark()}><IconRouted size={11} /></span>
    {/if}
    {#if catLabel?.text}
      <button
        class="cat-state tone-{catLabel.tone}"
        title={catRoot?.error || catRoot?.last_error || (catLabel.action ? "Click to fix" : "")}
        disabled={!catLabel.action}
        onclick={catRootAction}
      >{#if catLabel.tone === "busy"}<IconLoading size={10} class="spin" />{/if}{catLabel.text}</button>
    {/if}
    {#if folder.catalog_skeleton}
      <span class="cat-chip" title="Outline only. You see this folder because something inside it is shared with you. You cannot open it."><IconLock size={9} /> Outline only</span>
    {/if}
    {#if folder.catalog_state === "removed"}
      <span class="cat-mark warn" title="Removed from its catalog. You had local settings below it - right-click to keep it as your own or delete it."><IconAlertTriangle size={11} /></span>
    {/if}
    {#if isDynamicFolder}
      <span class="dyn-tag" title={dynamicTooltip}>{dynamicMeta?.provider ?? "dyn"}</span>
    {/if}
    {#if liveInSubtree > 0}
      <span class="live-badge" title="{liveInSubtree} connected">●{liveInSubtree}</span>
    {/if}
    {#if !isDynamicFolder}
      <span class="count">{hasChildren ? children.length + conns.length : ""}</span>
    {:else}
      {@const dc = (tree.dynamicEntries[folder.id] ?? []).length}
      {#if dc > 0}<span class="count">{dc}</span>{/if}
    {/if}
  </div>

  {#if expanded}
    <div class="children">
      {#each children as child (child.id)}
        <TreeNodeSelf folder={child} depth={depth + 1} />
      {/each}

      {#if isDynamicFolder}
        {#if dynamicBuckets.hosts.length > 0}
          <div class="row dyn-bucket" style="--depth: {depth + 1};">
            <span class="bucket-label">Hosts ({dynamicBuckets.hosts.length})</span>
          </div>
          {#each dynamicBuckets.hosts as e (e.id)}
            {@const HIc = dynamicEntryIcon(e.kind)}
            {@const dynLive = liveConnIds.has("dyn:" + e.id)}
            {@const dprobe = dynLive ? null : probeState.stateOf("dyn:" + e.id)}
            {@const dynStage = connectionActions.connectStage["dyn:" + e.id]}
            <div
              class="row dyn-entry"
              data-kind="dynamic"
              data-id={"dyn:" + e.id}
              class:stopped={e.status === "stopped"}
              class:disabled={tree.isDynamicEntryDisabled(folder.id, e.id)}
              class:live={dynLive}
              class:active-session={appPrefs.activeRowEmphasis && "dyn:" + e.id === activeConnId}
              class:selected={selection.isDynamicEntrySelected(folder.id, e.id) && !treeSessions.selectedUnder("dyn:" + e.id) && !treeBookmarks.selectedUnder("dyn:" + e.id)}
              style="--depth: {depth + 2};"
              role="treeitem"
              aria-selected={selection.isDynamicEntrySelected(folder.id, e.id)}
              tabindex="0"
              onclick={(ev) => onDynRowClick(ev, folder.id, e.id)}
              ondblclick={() => connectDynamic(folder.id, e)}
              oncontextmenu={(ev) => openDynMenu(ev, folder.id, e)}
              onkeydown={(ev) => {
                if (ev.key === "Enter") {
                  ev.preventDefault();
                  const selected = selection.selectedDynamicEntries();
                  if (selected.length > 1 && selection.isDynamicEntrySelected(folder.id, e.id)) {
                    connectionActions.connectDynamicMany(selected);
                  } else {
                    connectDynamic(folder.id, e);
                  }
                }
                else if (ev.key === " ") { ev.preventDefault(); void selectDynRow(folder.id, e.id); }
              }}
              title={tree.isDynamicEntryDisabled(folder.id, e.id) ? `${tree.dynamicDisabledTitle(folder.id)} (${e.hostname})` : `Click to inspect, double-click to connect (${e.hostname})`}
            >
              <span class="dyn-probe" class:live={dynLive}
                class:connecting={dynStage !== undefined && dynStage !== "Queued"}
                class:queued={dynStage === "Queued"}
                class:probe-up={dprobe === "up"} class:probe-down={dprobe === "down"}
                title={dynStage !== undefined ? (dynStage || "Connecting...") : dynLive ? "Connected" : dprobe === "up" ? "Reachable" : dprobe === "down" ? "Unreachable" : ""}
              >{dynStage !== undefined ? "◌" : dynLive ? "●" : (dprobe === "up" || dprobe === "down") ? "○" : ""}</span>
              <span class="dyn-icon"><HIc size={13} /></span>
              <span class="dyn-name">{e.name}</span>
              {#if bastionMark(dynRef(folder.id, e.external_id))}
                {@const m = bastionMark(dynRef(folder.id, e.external_id))!}
                <span class="jump-mark bastion" title={m.title}><IconBastion size={11} />{m.count}</span>
              {/if}
              <TreeSessionToggle connId={"dyn:" + e.id} />
              <TreeBookmarkToggle connId={"dyn:" + e.id} />
              <span class="dyn-host mono">{e.hostname}</span>
              {#if e.status === "stopped"}<span class="dyn-status">stopped</span>{/if}
            </div>
            <TreeSessionRows connId={"dyn:" + e.id} depth={depth + 3} />
            <TreeBookmarkRows connId={"dyn:" + e.id} depth={depth + 3} />
          {/each}
        {/if}
        {#if dynamicBuckets.guests.length > 0}
          <div class="row dyn-bucket" style="--depth: {depth + 1};">
            <span class="bucket-label">Guests ({dynamicBuckets.guests.length})</span>
          </div>
          {#each dynamicBuckets.guests as e (e.id)}
            {@const GIc = dynamicEntryIcon(e.kind)}
            {@const dynLive = liveConnIds.has("dyn:" + e.id)}
            {@const dprobe = dynLive ? null : probeState.stateOf("dyn:" + e.id)}
            {@const dynStage = connectionActions.connectStage["dyn:" + e.id]}
            <div
              class="row dyn-entry"
              data-kind="dynamic"
              data-id={"dyn:" + e.id}
              class:stopped={e.status === "stopped"}
              class:disabled={tree.isDynamicEntryDisabled(folder.id, e.id)}
              class:live={dynLive}
              class:active-session={appPrefs.activeRowEmphasis && "dyn:" + e.id === activeConnId}
              class:selected={selection.isDynamicEntrySelected(folder.id, e.id) && !treeSessions.selectedUnder("dyn:" + e.id) && !treeBookmarks.selectedUnder("dyn:" + e.id)}
              style="--depth: {depth + 2};"
              role="treeitem"
              aria-selected={selection.isDynamicEntrySelected(folder.id, e.id)}
              tabindex="0"
              onclick={(ev) => onDynRowClick(ev, folder.id, e.id)}
              ondblclick={() => connectDynamic(folder.id, e)}
              oncontextmenu={(ev) => openDynMenu(ev, folder.id, e)}
              onkeydown={(ev) => {
                if (ev.key === "Enter") {
                  ev.preventDefault();
                  const selected = selection.selectedDynamicEntries();
                  if (selected.length > 1 && selection.isDynamicEntrySelected(folder.id, e.id)) {
                    connectionActions.connectDynamicMany(selected);
                  } else {
                    connectDynamic(folder.id, e);
                  }
                }
                else if (ev.key === " ") { ev.preventDefault(); void selectDynRow(folder.id, e.id); }
              }}
              title={tree.isDynamicEntryDisabled(folder.id, e.id) ? `${tree.dynamicDisabledTitle(folder.id)} (${e.hostname})` : `Click to inspect, double-click to connect (${e.hostname})`}
            >
              <span class="dyn-probe" class:live={dynLive}
                class:connecting={dynStage !== undefined && dynStage !== "Queued"}
                class:queued={dynStage === "Queued"}
                class:probe-up={dprobe === "up"} class:probe-down={dprobe === "down"}
                title={dynStage !== undefined ? (dynStage || "Connecting...") : dynLive ? "Connected" : dprobe === "up" ? "Reachable" : dprobe === "down" ? "Unreachable" : ""}
              >{dynStage !== undefined ? "◌" : dynLive ? "●" : (dprobe === "up" || dprobe === "down") ? "○" : ""}</span>
              <span class="dyn-icon"><GIc size={13} /></span>
              <span class="dyn-kind mono">{e.kind === "guest_vm" ? "VM" : "LXC"}</span>
              <span class="dyn-name">{e.name}</span>
              {#if bastionMark(dynRef(folder.id, e.external_id))}
                {@const m = bastionMark(dynRef(folder.id, e.external_id))!}
                <span class="jump-mark bastion" title={m.title}><IconBastion size={11} />{m.count}</span>
              {/if}
              <TreeSessionToggle connId={"dyn:" + e.id} />
              <TreeBookmarkToggle connId={"dyn:" + e.id} />
              <span class="dyn-host mono">{e.hostname}</span>
              {#if e.status === "stopped"}<span class="dyn-status">stopped</span>{/if}
            </div>
            <TreeSessionRows connId={"dyn:" + e.id} depth={depth + 3} />
            <TreeBookmarkRows connId={"dyn:" + e.id} depth={depth + 3} />
          {/each}
        {/if}
        {#if !tree.dynamicEntries[folder.id]}
          <div class="row dyn-loading" style="--depth: {depth + 1};">Loading…</div>
        {/if}
      {/if}

      {#each conns as conn (conn.id)}
        {@const selConn = selection.isConnectionSelected(conn.id)}
        {@const isAnchor =
          selection.current.kind === "connection" &&
          selection.current.id === conn.id}
        {@const connStage = connectionActions.connectStage[conn.id]}
        {@const isConn = connectingId === conn.id || connStage !== undefined}
        {@const isLive = liveConnIds.has(conn.id)}
        {@const probe = isLive ? null : probeState.stateOf(conn.id)}
        {@const connColor = tree.resolveColorForConnection(conn.id)}
        {@const jumpChain = tree.resolveJumpChainForConnection(conn.id)}
        {@const rowTitle = jumpChain.length > 0
          ? `${conn.hostname}\nvia ${jumpChain.join(" -> ")}`
          : conn.hostname}
        {@const connOff = tree.isConnectionDisabled(conn.id)}
        <div
          class="row conn {indicatorClass('connection', conn.id)}"
          class:selected={selConn && !treeBookmarks.selectedUnder(conn.id) && !treeSessions.selectedUnder(conn.id) && !dbTreeSelectedUnder(conn.id)}
          class:anchor={isAnchor && selConn}
          class:connecting={isConn}
          class:live={isLive}
          class:tagged={!!connColor}
          class:tag-bg={!!connColor && appPrefs.tagBackground}
          class:active-session={appPrefs.activeRowEmphasis && conn.id === activeConnId}
          class:disabled={connOff}
          style="--depth: {depth + 1}; --tag-color: {connColor};"
          role="treeitem"
          tabindex="0"
          aria-selected={selConn}
          data-kind="connection"
          data-id={conn.id}
          draggable={!isConn && (!conn.catalog_id || catalogMovable(conn, !!(conn.folder_id && tree.folderById(conn.folder_id)?.catalog_writable))) && !renameState.editing("connection", conn.id)}
          title={connOff ? `${rowTitle}\nDisabled - right-click to enable` : rowTitle}
          onmousedown={recordMods}
          onclick={(e) => handleConnClick(e, conn.id, conn.name, conn.hostname)}
          oncontextmenu={(e) => openConnMenu(e, conn)}
          onkeydown={(e) => {
            if (e.key === "Enter") {
              e.preventDefault();
              // Multi-select active: fan out to every selected
              // connection. Single connection still hits quickConnect
              // so the existing dedupe + tab-add path keeps working.
              if (selection.multiCount() > 1 && selection.isConnectionSelected(conn.id)) {
                connectionActions.connectMany(selection.selectedConnectionIds());
              } else {
                quickConnect(conn.id, conn.name, conn.hostname);
              }
            } else if (e.key === " ") {
              e.preventDefault();
              selection.selectConnection(conn.id);
            }
          }}
          ondragstart={(e) => {
            if (isConn) return;
            const inMulti = selection.isConnectionSelected(conn.id) && selection.multiCount() > 1;
            if (inMulti) {
              const ids = selection.selectedConnectionIds();
              drag.startConnection(conn.id, ids);
              setMultiDragImage(e.dataTransfer, ids.length, ids.length === 1 ? "connection" : "connections");
            } else {
              drag.startConnection(conn.id);
            }
            e.dataTransfer!.effectAllowed = "move";
            e.stopPropagation();
          }}
          ondragend={() => drag.end()}
          ondragover={(e) => handleConnDragOver(e, e.currentTarget as HTMLElement, conn.id)}
          ondragleave={(e) => {
            if ((e.currentTarget as HTMLElement).contains(e.relatedTarget as Node)) return;
            if (drag.overTreeKind === "connection" && drag.overTreeId === conn.id) {
              drag.hoverTree(null, null, null);
            }
          }}
          ondrop={(e) => handleConnDrop(e, conn.id)}
        >
          <span class="chev dot" class:probe-up={probe === "up"} class:probe-down={probe === "down"}
            title={probe === "up" ? "Reachable" : probe === "down" ? "Unreachable" : ""}
          >{isLive ? "●" : (probe === "up" || probe === "down") ? "○" : " "}</span>
          <span class="icon">
            {#if isConn}
              <IconLoading size={14} class="spin" />
            {:else}
              <Icon imageId={conn.icon_image_id} iconName={conn.icon_name} iconColor={conn.icon_color} size={14}>
                {#if conn.protocol === "web"}<IconGlobe size={14} />{:else if conn.protocol === "local"}<IconTerminal size={14} />{:else}<IconHost size={14} />{/if}
              </Icon>
            {/if}
          </span>
          {#if renameState.editing("connection", conn.id)}
            <input
              class="rename"
              value={conn.name}
              use:renameInput
              onclick={(e) => e.stopPropagation()}
              ondblclick={(e) => e.stopPropagation()}
              onkeydown={(e) => {
                e.stopPropagation();
                if (e.key === "Enter") {
                  e.preventDefault();
                  commitRename("connection", conn.id, conn.name, e.currentTarget.value);
                } else if (e.key === "Escape") {
                  e.preventDefault();
                  renameDone = true;
                  renameState.end();
                }
              }}
              onblur={(e) => commitRename("connection", conn.id, conn.name, e.currentTarget.value)}
            />
          {:else}
            <span class="name">{conn.name}</span>
            {#if tunnels.byConnection(conn.id)}
              {@const tun = tunnels.byConnection(conn.id)!}
              <span class="tun-badge tun-{tun.state}" class:tun-degraded={tun.degraded} title="Tunnel: {tun.state}{tun.degraded ? " - a forward is not listening" : ""}{tun.error ? ` - ${tun.error}` : ""}"><IconTunnel size={11} /></span>
            {/if}
          {/if}
          {#if conn.favorite}<span class="fav" title="Favourite"><IconStar size={11} fill="var(--yellow)" /></span>{/if}
          {#if conn.catalog_state === "removed"}
            <span class="cat-mark warn" title="Removed from its catalog. It had your local settings - right-click to keep it as your own or delete it."><IconAlertTriangle size={11} /></span>
          {:else if catalogUnavailableRef(conn)}
            <span class="cat-mark warn" title="Uses a catalog value that is not available to you (deleted, or no access) - set your own in My settings"><IconAlertTriangle size={11} /></span>
          {/if}
          {#if bastionMark(conn.id)}
            {@const m = bastionMark(conn.id)!}
            <span class="jump-mark bastion" title={m.title}><IconBastion size={11} />{m.count}</span>
          {/if}
          {#if routedMark(conn)}
            <span class="jump-mark routed" title={routedMark(conn)}><IconRouted size={11} /></span>
          {/if}
          {#if loginMark(conn)}
            <span class="jump-mark own-login" title={loginMark(conn)}><IconUser size={11} /></span>
          {/if}
          <TreeSessionToggle connId={conn.id} />
          <TreeDbToggle connId={conn.id} />
          <TreeBookmarkToggle connId={conn.id} />
          {#if certBadge(conn.id)}
            {@const b = certBadge(conn.id)!}
            <span class="cert-badge" class:bad={b.bad} title={b.title}>{b.text}</span>
          {/if}
          {#if isConn}
            <span class="conn-hint" title={connStage || "Connecting..."}>{connStage === "Queued" ? "queued" : "connecting…"}</span>
          {:else if connectErrId === conn.id}
            <span class="conn-err" title={connectErr ?? ""}><IconX size={12} /></span>
          {:else if conn.protocol === "local"}
            <!-- The command may be multi-line now; collapse it to one line for
                 the row and keep the full text in the tooltip. -->
            <span class="host mono" title={conn.overrides?.initial_command || "local shell"}
              >{(conn.overrides?.initial_command || "local shell").replace(/\s*\n\s*/g, " ; ")}</span>
          {:else if conn.hostname}
            <span class="host">{conn.hostname}</span>
          {/if}
        </div>
        <TreeSessionRows connId={conn.id} depth={depth + 2} />
        <TreeDbRows connId={conn.id} depth={depth + 2} />
        <TreeBookmarkRows connId={conn.id} depth={depth + 2} />
      {/each}
    </div>
  {/if}
</div>

<style>
  /* Shared catalogs (see catalog.svelte.ts). */
  .cat-state {
    font-size: 10px; line-height: 1; padding: 2px 6px; margin-left: 4px; border-radius: 999px;
    background: none; display: inline-flex; align-items: center; gap: 3px; white-space: nowrap; cursor: pointer;
  }
  .cat-state:disabled { cursor: default; }
  .cat-state.tone-warn { color: var(--yellow-text); border: 1px solid color-mix(in srgb, var(--yellow) 45%, transparent); }
  .cat-state.tone-err { color: var(--red-text); border: 1px solid color-mix(in srgb, var(--red) 45%, transparent); }
  .cat-state.tone-busy { color: var(--sapphire-text); border: 1px solid color-mix(in srgb, var(--sapphire) 45%, transparent); }
  .cat-mark { display: inline-flex; align-items: center; margin-left: 3px; }
  .cat-mark.warn { color: var(--yellow-text); }
  .cat-mark.muted { opacity: 0.5; }
  .cat-chip {
    display: inline-flex; align-items: center; gap: 3px; margin-left: 5px; padding: 0 5px;
    border: 1px solid var(--surface1); border-radius: 999px; font-size: var(--fs-xs);
    color: var(--overlay1); font-style: normal; white-space: nowrap; flex: none;
  }
  .row.skeleton .name { opacity: 0.55; font-style: italic; }

  .row {
    display: flex;
    align-items: center;
    gap: 0.25rem;
    width: 100%;
    padding: var(--row-pad-y) 0.4rem var(--row-pad-y) calc(0.4rem + var(--depth, 0) * 1rem);
    background: transparent;
    color: inherit;
    cursor: pointer;
    border-radius: var(--r-sm);
    position: relative;
  }
  .row:hover { background: var(--surface0); }
  .row.selected { background: var(--surface1); }
  /* Unified selected-row visual for both static connections and
     dynamic-inventory entries. Same accent-tint background +
     left-edge accent strip so the two row types look identical
     when picked - earlier rules separated them which led to the
     light-theme regression where dynamic rows rendered with a
     darker tint than the regular ones (or vice-versa, depending
     on whether the user had tag-background enabled). */
  .row.conn.selected:not(.anchor),
  .row.dyn-entry.selected,
  .row.selected:not(.conn):not(.anchor):not(.dyn-entry) {
    background: color-mix(in oklab, var(--accent) 25%, var(--surface0));
    box-shadow: inset 2px 0 0 var(--blue);
  }
  .row:focus { outline: 1px solid var(--blue); outline-offset: -1px; }
  /* Color-tag: 3px stripe along the left edge via box-shadow (so it
     stacks cleanly with the drop-before/after pseudos and the
     selection's own inset shadow). */
  .row.tagged {
    box-shadow: inset 3px 0 0 var(--tag-color);
  }
  /* Multi-select extras already use inset 2px blue. Combine them. */
  .row.conn.selected.tagged:not(.anchor) {
    box-shadow: inset 3px 0 0 var(--tag-color), inset 5px 0 0 var(--blue);
  }
  /* Optional: tint the whole row with the tag colour. Driven by
     appPrefs.tagBackground via a class on the rows. color-mix gives
     us a low-opacity wash without per-tag CSS. */
  .row.tagged.tag-bg {
    background: color-mix(in srgb, var(--tag-color) 14%, transparent);
  }
  .row.tagged.tag-bg:hover {
    background: color-mix(in srgb, var(--tag-color) 22%, transparent);
  }
  .row.tagged.tag-bg.selected {
    background: color-mix(in srgb, var(--tag-color) 28%, var(--surface1));
  }
  /* "This is the row you're looking at" - the connection whose
     session backs the focused terminal pane. Bright cyan strip on
     the right edge so it's distinguishable from selection and the
     left-edge color tag. Driven by appPrefs.activeRowEmphasis. */
  .row.conn.active-session {
    box-shadow: inset -3px 0 0 var(--teal);
  }
  /* Same right-edge marker for the focused pane's dynamic entry. Dynamic
     rows carry no colour tag, so they need only the plain variant. */
  .row.dyn-entry.active-session {
    box-shadow: inset -3px 0 0 var(--teal);
  }
  .row.conn.tagged.active-session {
    box-shadow: inset 3px 0 0 var(--tag-color), inset -3px 0 0 var(--teal);
  }
  .row.conn.tagged.active-session.selected:not(.anchor) {
    box-shadow: inset 3px 0 0 var(--tag-color), inset 5px 0 0 var(--blue), inset -3px 0 0 var(--teal);
  }
  .chev { width: 1rem; color: var(--overlay0); font-size: var(--fs-md); line-height: 1; text-align: center; }
  /* The connection-row live indicator reuses .chev for alignment but is a
     status dot, not an expand caret - keep it small. */
  .chev.dot { font-size: var(--fs-xs); }
  /* Liveness-probe dot (hollow ○) shown when there's no live session: green =
     reachable, red = unreachable. Unknown shows nothing. */
  .chev.dot.probe-up { color: var(--green); }
  .chev.dot.probe-down { color: var(--red); }
  /* Dynamic-entry probe dot (same ○ semantics, sized to the dyn row). */
  .dyn-probe { width: 0.8rem; text-align: center; font-size: var(--fs-xs); flex: none; }
  /* Filled dot = a live session on this dynamic entry, mirroring the static
     connection row. Dynamic sessions key on the synthetic "dyn:<entryID>"
     connection id (see gotcha 50), which is what liveConnIds holds. */
  .dyn-probe.live { color: var(--green-text); }
  /* A connect in flight, including one queued behind another host's opkssh
     browser sign-in. Pulsing so it reads as "working" rather than a third
     steady probe state. */
  .dyn-probe.connecting { color: var(--yellow-text); animation: dyn-pulse 1s ease-in-out infinite; }
  /* Waiting its turn behind the bulk-connect throttle - shown, but calmer
     than an attempt that is actually running, so the two read differently. */
  .dyn-probe.queued { color: var(--overlay1); }
  @keyframes dyn-pulse { 0%, 100% { opacity: 1; } 50% { opacity: 0.35; } }
  .dyn-probe.probe-up { color: var(--green-text); }
  .dyn-probe.probe-down { color: var(--red-text); }
  /* Touch: bigger rows + a wider chevron hit area so folders are easy to
     expand with a fingertip. The whole folder row also toggles on tap
     (see onFolderRowClick), this just makes the chevron itself forgiving. */
  @media (pointer: coarse) {
    .row { padding-top: 0.5rem; padding-bottom: 0.5rem; }
    .chev { width: 1.8rem; font-size: var(--fs-md); }
  }
  .icon { width: 1.2rem; text-align: center; font-size: var(--fs-sm); }
  /* The name must survive a long subtitle: without a min-width a flex item
     refuses to shrink below its content, so a local connection whose Command
     is a whole script pushed the name out of the row entirely. */
  /* Inline rename field. Sized and styled to sit in the row without
     changing its height, so the tree does not jump when F2 is pressed. */
  .rename {
    flex: 1 1 auto;
    min-width: 0;
    font: inherit;
    color: var(--text);
    background: var(--base);
    border: 1px solid var(--blue);
    border-radius: var(--r-sm);
    padding: 0 0.2rem;
    margin: 0;
    outline: none;
  }
  .cert-badge {
    flex-shrink: 0; font-size: var(--fs-xs); padding: 0 0.35rem; border-radius: var(--r-md); margin-right: 0.2rem;
    color: var(--tint-text, var(--yellow-text)); background: color-mix(in srgb, var(--yellow) 16%, transparent);
  }
  .jump-mark {
    flex-shrink: 0; display: inline-flex; align-items: center; gap: 0.15rem;
    font-size: var(--fs-xs); margin-right: 0.25rem; color: var(--overlay1);
  }
  .jump-mark.own-login { color: var(--peach-text); }
  .jump-mark.folder-jump { color: var(--teal-text); }
  .jump-mark.bastion {
    color: var(--tint-text, var(--teal-text)); padding: 0 0.3rem; border-radius: var(--r-md);
    background: color-mix(in srgb, var(--teal) 14%, transparent);
  }
  .cert-badge.bad { color: var(--tint-text, var(--red-text)); background: color-mix(in srgb, var(--red) 16%, transparent); }
  .name { flex: 1; min-width: 4rem; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .count { color: var(--overlay1); font-size: var(--fs-sm); }
  /* .host doubles as the local-shell Command, which can be arbitrarily long -
     cap it and ellipsise, and let it give up space before the name does. */
  .selected > .host { color: var(--tint-text, var(--subtext1)); }
  .host {
    color: var(--overlay1);
    font-size: var(--fs-sm);
    margin-left: 0.4rem;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    flex-shrink: 2;
    min-width: 0;
    max-width: 60%;
  }
  .row.connecting { opacity: 0.7; cursor: wait; }
  .row.conn.live .name { font-weight: 600; color: var(--green-text); }
  .row.conn.live .chev { color: var(--green); }
  /* Dynamic entries get the same live emphasis as saved connections - the
     row is the same kind of thing to the user, so it should not read
     differently just because the host came from an inventory. */
  .row.dyn-entry.live .dyn-name { font-weight: 600; color: var(--green-text); }
  .name.has-live { color: var(--green-text); font-weight: 600; }
  .live-badge {
    color: var(--tint-text, var(--green-text));
    font-size: var(--fs-xs);
    background: color-mix(in oklab, var(--green) 12%, var(--bg-panel));
    padding: 0.05rem 0.4rem;
    border-radius: 999px;
    margin-left: 0.3rem;
  }
  .conn-hint { color: var(--yellow-text); font-size: var(--fs-xs); margin-left: 0.3rem; }
  /* Tunnel-only connection: state of its tunnel (app_tunnels.go). */
  .tun-badge { display: inline-flex; align-items: center; margin-left: 0.3rem; color: var(--overlay0); flex-shrink: 0; }
  .tun-badge.tun-connected { color: var(--green-text); }
  .tun-badge.tun-connecting, .tun-badge.tun-reconnecting { color: var(--yellow-text); }
  .tun-badge.tun-error { color: var(--red-text); }
  .tun-badge.tun-connected.tun-degraded { color: var(--yellow-text); }
  .fav { color: var(--yellow-text); font-size: var(--fs-sm); margin-left: 0.25rem; }
  .conn-err  { color: var(--red-text); font-size: var(--fs-sm); margin-left: 0.3rem; cursor: help; }

  /* Drop indicators */
  .row.drop-before::before,
  .row.drop-after::after {
    content: "";
    position: absolute;
    left: 0;
    right: 0;
    height: 2px;
    background: var(--blue);
    z-index: 5;
  }
  .row.drop-before::before { top: -1px; }
  .row.drop-after::after   { bottom: -1px; }
  .row.drop-inside {
    background: var(--blue)33;
    outline: 1px dashed var(--blue);
    outline-offset: -2px;
  }
  /* Dynamic folder accent: globe icon + tinted name + provider pill */
  .icon.dyn-icon { color: var(--teal); }
  .name.dyn-name { color: var(--teal-text); }
  .dyn-tag {
    color: var(--tint-text, var(--teal-text));
    background: color-mix(in oklab, var(--teal) 16%, var(--bg-panel));
    font-size: var(--fs-xs);
    text-transform: uppercase;
    letter-spacing: 0.05em;
    padding: 0.05rem 0.35rem;
    border-radius: var(--r-sm);
    margin-left: 0.3rem;
  }
  .dyn-err-dot {
    color: var(--red);
    background: color-mix(in oklab, var(--red) 12%, var(--bg-panel));
    border: 0;
    padding: 0;
    width: 14px;
    height: 14px;
    border-radius: 50%;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    font-size: var(--fs-xs);
    font-weight: 700;
    margin-left: 0.2rem;
    cursor: pointer;
    font-family: inherit;
  }
  .dyn-err-dot:hover {
    background: var(--red);
    color: var(--on-accent);
  }

  /* Dynamic inventory rows */
  .row.dyn-bucket {
    cursor: default;
    pointer-events: none;
    color: var(--overlay0);
    font-size: var(--fs-xs);
    text-transform: uppercase;
    letter-spacing: 0.05em;
    padding-top: 0.35rem;
    padding-bottom: 0.1rem;
  }
  .row.dyn-bucket:hover { background: transparent; }
  .row.dyn-loading {
    color: var(--overlay0);
    font-style: italic;
    cursor: default;
    pointer-events: none;
  }
  .row.dyn-entry {
    gap: 0.5rem;
  }
  .row.dyn-entry .dyn-icon {
    display: inline-flex;
    align-items: center;
    color: var(--subtext0);
    flex-shrink: 0;
  }
  .row.dyn-entry .dyn-name { color: var(--text); flex-shrink: 1; }
  .row.dyn-entry .dyn-host {
    color: var(--subtext0);
    font-size: var(--fs-xs);
    font-family: ui-monospace, monospace;
    flex-shrink: 1;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .row.dyn-entry .dyn-kind {
    color: var(--overlay0);
    font-size: var(--fs-xs);
    background: var(--surface0);
    padding: 0.05rem 0.3rem;
    border-radius: var(--r-sm);
    font-family: ui-monospace, monospace;
  }
  .row.dyn-entry .dyn-status {
    color: var(--tint-text, var(--yellow-text));
    font-size: var(--fs-xs);
    background: color-mix(in oklab, var(--yellow) 14%, var(--bg-panel));
    padding: 0.05rem 0.3rem;
    border-radius: var(--r-sm);
    margin-left: auto;
  }
  .row.dyn-entry.stopped .dyn-name,
  .row.dyn-entry.stopped .dyn-host { opacity: 0.55; }
  /* Disabled (parked) rows: still there, clearly not in use. */
  .row.disabled { opacity: 0.45; }
  .row.disabled .name, .row.disabled .dyn-name { font-style: italic; }
</style>
