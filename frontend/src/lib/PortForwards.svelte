<script lang="ts">
  import { onMount } from "svelte";
  import { registerUnsaved, confirmLeave } from "./unsaved.svelte.ts";
  import {
    api,
    type PortForward,
    type ForwardStatus,
    type Connection,
    type ProxyBookmark,
    type PortCheckResult,
    type CatalogRecordInfo,
    type CatalogEditInput,
    type CatalogSaveResult,
    type ForwardUpdateInput,
  } from "./api";
  import { isSshTab, sessions, tree } from "./stores.svelte";
  import { showPrompt } from "./promptModal.svelte.ts";
  import { showConfirm } from "./confirmModal.svelte.ts";
  import { toast } from "./toast.svelte";
  import { copyText } from "./clipboard";
  import { IconGlobe, IconBookmark, IconUsers, IconAlertTriangle } from "./iconMap";
  import { bookmarkAt, browseHost, replaceBookmark, sharedBookmarks, withPortPlaceholder } from "./forwardBookmarks";
  import { treeBookmarks, connectOwner } from "./treeBookmarks.svelte";
  import { errMsg } from "./connectErrors";
  import { connectionActions } from "./connectionActions.svelte";
  import { tunnels } from "./tunnels.svelte.ts";

  interface Props {
    /** A saved connection, or an inventory host as "dyn:<entry id>" with
     *  its name and address (no catalog, no tunnel). */
    connection: Pick<Connection, "id" | "name" | "hostname" | "catalog_id">;
  }
  let { connection }: Props = $props();

  // The view stays mounted while the selection changes: a list is shown (and
  // its Start works) only for the connection it was read for.
  let loaded = $state<{ owner: string; list: PortForward[] }>({ owner: "", list: [] });
  const specs = $derived(loaded.owner === connection.id ? loaded.list : []);
  let active = $state<ForwardStatus[]>([]);
  let err = $state<string | null>(null);

  // A tunnel-only connection's forwards belong to its tunnel session (no
  // tab), so while the tunnel is up this list reads and drives THAT session.
  // A terminal opened on the same connection does not start the forwards the
  // tunnel holds, and starting them there only fails with "port in use".
  const tunnel = $derived(tunnels.byConnection(connection.id));
  const tunnelSessionId = $derived(
    tunnel?.state === "connected" ? tunnel.session_id : undefined
  );

  // The active SSH session for this connection (if any). Used to start
  // forwards on demand. If multiple sessions exist for the same connection
  // we use the most recently opened one; a running tunnel wins.
  const activeSession = $derived(
    tunnelSessionId
      ? { sessionId: tunnelSessionId }
      : sessions.tabs
          .filter((t) => t.connectionId === connection.id && t.status === "connected" && isSshTab(t))
          .at(-1)
  );

  // While a session for this connection is mid-reconnect, its forwards are torn
  // down and will be restored on success. Show "reconnecting" instead of the
  // bare "stopped" so the user knows they're coming back.
  const reconnecting = $derived(
    tunnel?.state === "connecting" || tunnel?.state === "reconnecting" ||
    sessions.tabs.some(
      (t) => t.connectionId === connection.id && t.status === "reconnecting"
    )
  );

  // A stopped tunnel: "start" means start the tunnel (it brings up the
  // auto-start forwards), not open a terminal tab to hang the forward on.
  // Not for forwards started one by one: there each row starts its own.
  const tunnelStopped = $derived(!!tunnel && !tunnel.single && !tunnelSessionId && !reconnecting);

  // Live state of THIS connection's forwards, whichever session runs them:
  // the tunnel, a terminal tab, or a terminal next to a running tunnel (the
  // pool keys forwards by spec id, so each spec runs in at most one).
  async function liveForwards(): Promise<ForwardStatus[]> {
    const ids = new Set(specs.map((f) => f.id));
    const all = (await api.forwardsActive("")) ?? [];
    return all.filter((f) => ids.has(f.id));
  }

  // Lists can overlap, and the view stays mounted across connections: only
  // the newest request, for the connection still shown, is applied.
  let reloadGen = 0;
  async function reload() {
    err = null;
    const gen = ++reloadGen;
    const connId = connection.id;
    try {
      const list = (await api.forwardsList(connId)) ?? [];
      if (gen !== reloadGen || connId !== connection.id) return;
      loaded = { owner: connId, list };
      // The forward being edited is gone (deleted here or elsewhere): its
      // form would only fail to save, and a failed save blocks leaving.
      if (editingForwardId && !specs.some((s) => s.id === editingForwardId)) cancelForm();
      const live = await liveForwards();
      if (gen === reloadGen) active = live;
    } catch (e) {
      if (gen === reloadGen) err = errMsg(e);
    }
    // Bookmarks pinned to the tree hang off these specs.
    void treeBookmarks.refresh();
  }

  onMount(() => {
    reload();
    // Light polling of live status while this view is mounted. 2s feels
    // responsive without spamming the backend.
    const t = setInterval(async () => {
      try {
        active = await liveForwards();
      } catch {}
    }, 2000);
    return () => clearInterval(t);
  });

  $effect(() => {
    void connection.id;
    void activeSession?.sessionId;
    reload();
  });

  // ---------- create form ----------

  let showAdd = $state(false);
  let nKind = $state<"local" | "remote" | "dynamic">("local");
  // Bind address: for local/dynamic this is the LOCAL listen address; for
  // remote it's the address bound on the REMOTE host. 127.0.0.1 (loopback)
  // is the safe default for every kind - the user can widen it (e.g. to the
  // host's LAN IP, or 0.0.0.0) when they want the listener reachable from
  // other machines. nLocalAddrTouched tracks whether the user edited it, so
  // switching kind can reset the default without clobbering a custom value.
  let nLocalAddr = $state("127.0.0.1");
  let nLocalAddrTouched = $state(false);
  let nLocalPort = $state<number | undefined>(undefined);
  // Target host (the RemoteHost field). Semantics flip by kind:
  //   local  -L: the host to reach FROM the server (e.g. db.internal, or
  //              127.0.0.1 for a service on the server itself).
  //   remote -R: the host to reach ON THIS machine (e.g. 127.0.0.1 for a
  //              local squid/proxy). Confusingly stored in remote_host.
  // 127.0.0.1 is the most common default for both; the user can change it.
  let nRemoteHost = $state("127.0.0.1");
  let nRemoteHostTouched = $state(false);
  let nRemotePort = $state<number | undefined>(undefined);
  let nAutoStart = $state(false);
  let nDesc = $state("");
  // "" = the default for this kind (the user's own browser for a local
  // forward, an isolated profile for SOCKS). See SshLaunchBrowser.
  let nBrowserMode = $state("");

  // Local port conflicts, checked as the port is typed: another saved
  // tunnel on the same port, or something listening there right now.
  // Remote forwards bind on the server, so there is nothing to check here.
  let portCheck = $state<PortCheckResult | null>(null);
  $effect(() => {
    const port = nLocalPort;
    const addr = nLocalAddr;
    const kind = nKind;
    const self = editingForwardId ?? "";
    if (!showAdd || kind === "remote" || !port) {
      portCheck = null;
      return;
    }
    const t = setTimeout(async () => {
      try {
        portCheck = await api.forwardsPortCheck(addr || "127.0.0.1", port, self);
      } catch {
        portCheck = null;
      }
    }, 300);
    return () => clearTimeout(t);
  });

  // Reset the address defaults to loopback when the user switches kind,
  // unless they've typed their own value. Keeps both fields meaningful per
  // kind without surprising edits.
  $effect(() => {
    void nKind;
    if (!nLocalAddrTouched) nLocalAddr = "127.0.0.1";
    if (!nRemoteHostTouched) nRemoteHost = "127.0.0.1";
  });

  function resetForm() {
    nKind = "local";
    nLocalAddr = "127.0.0.1";
    nLocalAddrTouched = false;
    nLocalPort = undefined;
    nRemoteHost = "127.0.0.1";
    nRemoteHostTouched = false;
    nRemotePort = undefined;
    nAutoStart = false;
    nDesc = "";
    nBrowserMode = "";
    // The catalog edit state belongs to the form that closed.
    fwRec = null;
    fwRecordMode = false;
    recBms = [];
    fwConflict = null;
    suggestedAutoStart = false;
  }

  // Editing an existing forward reuses this same form. null = create mode.
  // The forward's KIND is immutable (local/remote/dynamic change the whole
  // semantics + backend listener), so the kind select is disabled while
  // editing - delete + recreate to change it.
  let editingForwardId = $state<string | null>(null);
  // Shared catalogs: a catalog forward's definition is the catalog's; the
  // user owns its local port, auto start, bookmarks, browser mode and an
  // on / off switch. The catalog's auto_start is only a suggestion.
  const editingSpec = $derived(specs.find((x) => x.id === editingForwardId));
  const editingCatalogFw = $derived(!!editingSpec?.remote_uuid);
  let suggestedAutoStart = $state(false);
  // Writers of the connection's catalog folder: a catalog forward's record
  // can be edited for everyone ("Catalog record"), and a new forward can
  // go into the catalog. "My settings" stays the default.
  let connWritable = $state(false);
  let fwRec = $state<CatalogRecordInfo | null>(null);
  let fwRecordMode = $state(false);
  // Record mode: the forward's shared bookmarks (catalog revision 6), as
  // the writer edits them for everyone.
  let recBms = $state<ProxyBookmark[]>([]);
  // A catalog bookmark that one of the user's own already has (same URL)
  // is not shown twice (theirs is the one with the tree pin): see
  // sharedBookmarks.
  let fwConflict = $state<{ input: CatalogEditInput; plan: NonNullable<CatalogSaveResult["plan"]> } | null>(null);
  let addToCatalog = $state(false);
  const fwLocked = $derived(editingCatalogFw && !fwRecordMode);
  $effect(() => {
    const c = connection;
    connWritable = false;
    if (!c.catalog_id) return;
    api.catalogRecord("connections", c.id).then((r) => { if (c.id === connection.id) connWritable = !!r.can_write; }).catch(() => {});
  });
  function setFwRecordMode(on: boolean) {
    fwRecordMode = on;
    fwConflict = null;
    const spec = editingSpec;
    if (!spec) return;
    // The form shows the catalog's values in record mode, the user's own otherwise.
    const f = on ? fwRec?.form : null;
    nLocalAddr = (f ? f.local_addr : spec.local_addr) ?? "127.0.0.1";
    nLocalPort = (f ? f.local_port : spec.local_port) ?? undefined;
    nRemoteHost = (f ? f.remote_host : spec.remote_host) ?? "127.0.0.1";
    nRemotePort = (f ? f.remote_port : spec.remote_port) ?? undefined;
    nAutoStart = f ? f.auto_start : spec.auto_start;
    nDesc = (f ? f.description : spec.description) ?? "";
    recBms = f ? (f.bookmarks ?? []).map((b) => ({ name: b.name, url: b.url })) : [];
    formBase = formSnap();
  }
  async function saveForwardRecord(input?: CatalogEditInput): Promise<boolean> {
    if (!fwRec?.form || !editingForwardId) return false;
    const edited = { ...fwRec.form, local_addr: nLocalAddr || null, local_port: portOrUndef(nLocalPort) ?? null,
      remote_host: nKind === "dynamic" ? null : nRemoteHost || null, remote_port: nKind === "dynamic" ? null : portOrUndef(nRemotePort) ?? null,
      auto_start: nAutoStart, description: nDesc,
      bookmarks: recBms.map((b) => ({ name: b.name.trim(), url: b.url.trim() })).filter((b) => b.name || b.url) };
    const inp: CatalogEditInput = input ?? { kind: "forwards", local_id: editingForwardId, rev: fwRec.rev, loaded: fwRec.form, edited, accept_rev: 0, resolve: {}, slot_names: {} };
    let r: CatalogSaveResult;
    try {
      r = await api.catalogRecordSave(inp);
    } catch (e) {
      err = errMsg(e);
      return false;
    }
    if (r.saved) {
      fwConflict = null;
      cancelForm();
      await reload();
      toast.ok("Saved to the catalog");
      return true;
    }
    if (r.plan?.conflicts?.length) {
      fwConflict = { input: { ...inp, accept_rev: r.plan.conflict_rev ?? 0, resolve: Object.fromEntries(r.plan.conflicts.filter((c) => c.both).map((c) => [c.field, "mine"])) }, plan: r.plan };
      return false;
    }
    err = r.message ?? "not saved";
    return false;
  }
  async function deleteForEveryone(spec: PortForward) {
    const ok = await showConfirm({ title: "Delete for everyone", message: `Delete "${spec.description || spec.kind + " forward"}" from the catalog? It goes for everyone with access, and your own settings on it go too.`, okLabel: "Delete for everyone", danger: true });
    if (!ok) return;
    try {
      await api.catalogDelete("forwards", spec.id, false);
      await reload();
    } catch (e) {
      err = errMsg(e);
    }
  }
  async function toggleDisabled(spec: PortForward) {
    try {
      await api.forwardsSetDisabled(spec.id, !spec.disabled);
      await reload();
    } catch (e) {
      toast.err((spec.disabled ? "Enable: " : "Disable: ") + errMsg(e), 8000);
    }
  }

  async function openEditForward(spec: PortForward) {
    // A save in flight closes the form when it lands.
    if (fwSaving) return;
    // The same forward is already open: keep what is typed.
    if (showAdd && spec.id === editingForwardId) return;
    // Another forward's half-edited form would be overwritten: ask first.
    if (!(await confirmLeave(["tab"]))) return;
    editingForwardId = spec.id;
    nKind = spec.kind;
    nLocalAddr = spec.local_addr ?? "127.0.0.1";
    nLocalAddrTouched = true; // don't let the kind-switch effect clobber it
    nLocalPort = spec.local_port ?? undefined;
    nRemoteHost = spec.remote_host ?? "127.0.0.1";
    nRemoteHostTouched = true;
    nRemotePort = spec.remote_port ?? undefined;
    nAutoStart = spec.auto_start;
    nDesc = spec.description ?? "";
    nBrowserMode = spec.browser_mode ?? "";
    suggestedAutoStart = false;
    fwRec = null;
    fwRecordMode = false;
    recBms = [];
    fwConflict = null;
    if (spec.remote_uuid) {
      // Applied only while this forward's form is still the one open.
      const want = spec.id;
      api.catalogRecord("forwards", want).then((r) => {
        if (editingForwardId !== want) return;
        fwRec = r;
        suggestedAutoStart = !!r.suggested_auto_start;
      }).catch(() => {});
    }
    showAdd = true;
    formBase = formSnap();
  }

  function openAdd() {
    if (fwSaving) return;
    resetForm();
    addToCatalog = false;
    showAdd = true;
    formBase = formSnap();
  }

  // Unsaved-edit guard: the form's values when it opened, so switching the
  // editor tab or the selection asks before dropping what was typed.
  let formBase = $state("");
  function formSnap(): string {
    return JSON.stringify([nKind, nLocalAddr, nLocalPort ?? null, nRemoteHost, nRemotePort ?? null, nAutoStart, nDesc, nBrowserMode, recBms]);
  }
  const formDirty = $derived(showAdd && formSnap() !== formBase);
  $effect(() => registerUnsaved({
    label: () => `the ${editingForwardId ? "edited" : "new"} forward on ${connection.name}`,
    dirty: () => formDirty,
    busy: () => fwSaving,
    save: submitForward,
    discard: cancelForm,
    scope: "tab",
  }));

  function cancelForm() {
    showAdd = false;
    editingForwardId = null;
    resetForm();
  }

  // This view stays mounted while the selected connection changes. A form
  // left open (a clean one passes the unsaved guard without a prompt) would
  // otherwise sit under the next connection and save the previous one's
  // forward. A dirty one was already saved or discarded by the guard.
  let formConnId: string | null = null;
  $effect(() => {
    const id = connection.id;
    if (id === formConnId) return;
    formConnId = id;
    cancelForm();
    addBookmarkFor = null;
    editBmIndex = null;
  });

  let fwSaving = $state(false);
  async function submitForward(): Promise<boolean> {
    if (fwSaving) return false;
    fwSaving = true;
    try {
      if (editingForwardId && fwRecordMode) return await saveForwardRecord();
      return editingForwardId ? await updateForward() : await createForward();
    } finally {
      fwSaving = false;
    }
  }

  async function createForward(): Promise<boolean> {
    err = null;
    if (addToCatalog && connection.catalog_id) {
      try {
        await api.catalogCreate({ catalog_id: connection.catalog_id, kind: "forwards", parent_id: connection.id, form: {
          kind: nKind, local_addr: nLocalAddr || null, local_port: portOrUndef(nLocalPort) ?? null,
          remote_host: nKind === "dynamic" ? null : nRemoteHost || null, remote_port: nKind === "dynamic" ? null : portOrUndef(nRemotePort) ?? null,
          auto_start: nAutoStart, description: nDesc } });
        showAdd = false;
        resetForm();
        await reload();
        return true;
      } catch (e: any) {
        err = errMsg(e);
        return false;
      }
    }
    try {
      await api.forwardsCreate({
        connection_id: connection.id,
        kind: nKind,
        local_addr: nLocalAddr || undefined,
        local_port: portOrUndef(nLocalPort),
        remote_host: nKind === "dynamic" ? undefined : nRemoteHost || undefined,
        remote_port: nKind === "dynamic" ? undefined : portOrUndef(nRemotePort),
        auto_start: nAutoStart,
        description: nDesc,
      });
      showAdd = false;
      resetForm();
      await reload();
      return true;
    } catch (e: any) {
      err = errMsg(e);
      return false;
    }
  }

  // Partial update via the backend's clear-flags: an emptied field is
  // cleared (back to inherit/null) rather than left unchanged.
  // A cleared number input binds null, not undefined; 0 is the placeholder's
  // "auto". Both mean "no port" - send a clear, not a value the backend
  // would ignore (that kept the old fixed port when switching to auto).
  function portOrUndef(v: number | null | undefined): number | undefined {
    return typeof v === "number" && Number.isFinite(v) && v > 0 ? v : undefined;
  }

  async function updateForward(): Promise<boolean> {
    if (!editingForwardId) return false;
    err = null;
    const isDyn = nKind === "dynamic";
    const localPort = portOrUndef(nLocalPort);
    const remotePort = portOrUndef(nRemotePort);
    try {
      if (editingCatalogFw) {
        // My settings on a catalog forward: only this user's own fields;
        // the shared ones (and their clear flags) are the catalog's.
        await api.forwardsUpdate({
          id: editingForwardId,
          local_port: localPort,
          clear_local_port: localPort === undefined,
          auto_start: nAutoStart,
          browser_mode: nBrowserMode,
        } as ForwardUpdateInput);
        cancelForm();
        await reload();
        return true;
      }
      await api.forwardsUpdate({
        id: editingForwardId,
        local_addr: nLocalAddr || undefined,
        clear_local_addr: !nLocalAddr,
        local_port: localPort,
        clear_local_port: localPort === undefined,
        // dynamic forwards have no remote host/port - always clear them.
        remote_host: isDyn ? undefined : (nRemoteHost || undefined),
        clear_remote_host: isDyn || !nRemoteHost,
        remote_port: isDyn ? undefined : remotePort,
        clear_remote_port: isDyn || remotePort === undefined,
        auto_start: nAutoStart,
        description: nDesc,
        browser_mode: nBrowserMode,
      });
      cancelForm();
      await reload();
      return true;
    } catch (e: any) {
      err = errMsg(e);
      return false;
    }
  }

  async function removeForward(id: string) {
    const ok = await showConfirm({
      title: "Delete forward",
      message: "Delete this forward?",
      okLabel: "Delete",
      danger: true,
    });
    if (!ok) return;
    try {
      await api.forwardsDelete(id);
      await reload();
    } catch (e: any) {
      err = errMsg(e);
    }
  }

  // ensureSession returns a live session id for this connection,
  // opening one on demand if nothing is connected yet. Mirrors the
  // quick palette: starting a tunnel or opening a bookmark from here no
  // longer requires connecting first - we connect for you and give the
  // session a visible tab. Returns null on failure (already surfaced).
  let connecting = $state(false);
  async function ensureSession(): Promise<string | null> {
    if (activeSession) return activeSession.sessionId;
    connecting = true;
    err = null;
    // A saved connection or an inventory host, tracked in the store so the
    // Connect button and the tree row show it.
    try {
      return await connectOwner(connection.id);
    } catch (e: any) {
      err = errMsg(e);
      return null;
    } finally {
      connecting = false;
    }
  }

  // A fixed port that turned out to be taken can still be started once on
  // a free port; the saved port stays as it is.
  let freePortFor = $state<PortForward | null>(null);
  const PORT_TAKEN = /local port \d+ is (already used by|in use by)/;

  // Not connected: only this forward comes up, with no shell and none of the
  // connection's others. An inventory host has no row to hold such a session,
  // it is opened as usual.
  const alone = $derived(!activeSession && !connection.id.startsWith("dyn:"));
  async function startAlone(spec: PortForward, freePort = false): Promise<ForwardStatus | null> {
    connecting = true;
    try {
      return await tunnels.startForward(connection.id, spec.id, freePort);
    } finally {
      connecting = false;
    }
  }

  async function startForward(spec: PortForward) {
    err = null;
    freePortFor = null;
    try {
      if (alone) {
        await startAlone(spec);
      } else {
        const sid = await ensureSession();
        if (!sid) return;
        await api.forwardsStart(spec.id, sid);
      }
      await reload();
    } catch (e: any) {
      err = errMsg(e);
      if (spec.local_port && spec.kind !== "remote" && PORT_TAKEN.test(err)) freePortFor = spec;
    }
  }

  async function startOnFreePort(spec: PortForward) {
    err = null;
    freePortFor = null;
    try {
      let st: ForwardStatus | null;
      if (alone) {
        st = await startAlone(spec, true);
      } else {
        const sid = await ensureSession();
        if (!sid) return;
        st = await api.forwardsStartFreePort(spec.id, sid);
      }
      if (!st) return;
      toast.info(`Started on port ${st.local_port} for this run`);
      await reload();
    } catch (e: any) {
      err = errMsg(e);
    }
  }

  async function stopForward(spec: PortForward) {
    try {
      await api.forwardsStop(spec.id);
      await reload();
    } catch (e: any) {
      err = errMsg(e);
    }
  }

  // A local forward already points at one place, so the prompt starts
  // filled in with it rather than a bare "https://" the user has to
  // retype every time.
  //
  // A forward on port 0 has no port to write down: the OS assigns one
  // at start, and a different one on the next run. Those get the
  // {port} placeholder, which the backend resolves against the live
  // listener when the URL is opened (see expandForwardURL) - so a
  // bookmark saved from this prompt keeps working across restarts.
  function defaultURL(spec: PortForward): string {
    if (spec.kind !== "local") return "https://";
    const host = browseHost(spec.local_addr);
    if (spec.local_port) return `http://${host}:${spec.local_port}`;
    // Auto port. The live one is the more useful thing to open right
    // now, but {port} is the more useful thing to SAVE, so offer the
    // placeholder and let the hint below the field explain it. The
    // backend resolves either form.
    return `http://${host}:{port}`;
  }

  // The port it listens on now is not the saved one (Start on a free port).
  const movedPort = (spec: PortForward): number => {
    const st = statusOf(spec.id);
    return spec.kind === "local" && spec.local_port && st?.state === "listening" && st.local_port !== spec.local_port ? st.local_port : 0;
  };

  async function launchBrowser(spec: PortForward, url?: string) {
    err = null;
    // Start the tunnel BEFORE prompting. On an auto-port forward the
    // port does not exist until the listener is up, so prompting first
    // would offer a URL nobody could have filled in correctly.
    const sid = await ensureSession();
    if (!sid) return;
    try {
      if (!statusOf(spec.id) || statusOf(spec.id)?.state !== "listening") {
        await api.forwardsStart(spec.id, sid);
        await reload();
      }
    } catch (e: any) {
      err = errMsg(e);
      return;
    }
    const target = url ?? await showPrompt("URL to open:", movedPort(spec) ? `http://${browseHost(spec.local_addr)}:${movedPort(spec)}` : defaultURL(spec)) ?? "";
    if (!target) return;
    try {
      await api.sshLaunchBrowser(spec.id, target);
    } catch (e: any) {
      err = errMsg(e);
      return;
    }
    // Typed by hand: offer to keep it.
    const port = movedPort(spec) || (spec.kind === "local" && !spec.local_port ? statusOf(spec.id)?.local_port : 0);
    const save = port ? withPortPlaceholder(target, spec.local_addr, port) : target;
    const known = [...(spec.bookmarks ?? []), ...sharedBookmarks(spec)].some((b) => b.url === save || b.url === target);
    offerSave = !url && !known ? { spec: spec.id, url: save, opened: target } : null;
  }

  // The page just opened by hand, offered as a bookmark on its forward.
  let offerSave = $state<{ spec: string; url: string; opened: string } | null>(null);
  async function saveOffered(spec: PortForward, url: string) {
    await openAddBookmark(spec);
    if (addBookmarkFor !== spec.id || editBmIndex !== null) return;
    newBmUrl = url;
    offerSave = null;
  }

  // Bookmark management - one inline form open at a time (keyed by spec.id).
  // editBmIndex distinguishes add (null) from editing an existing bookmark
  // at that index; the same form markup + state is reused for both.
  let addBookmarkFor = $state<string | null>(null);
  let editBmIndex = $state<number | null>(null);
  // The bookmark as it was when its form was opened.
  let editBmWas: ProxyBookmark | null = null;
  let newBmName = $state("");
  let newBmUrl = $state("");
  let newBmInTree = $state(false);

  // The bookmark form is a draft of its own: the values it opened with,
  // so a tab switch or a selection change asks before dropping it.
  let bmBase = "";
  const bmSnap = () => JSON.stringify([newBmName, newBmUrl, newBmInTree]);
  const bmDirty = $derived(addBookmarkFor !== null && bmSnap() !== bmBase);
  $effect(() => registerUnsaved({
    label: () => `the bookmark on ${connection.name}`,
    dirty: () => bmDirty,
    busy: () => bmSaving,
    save: async () => {
      const spec = specs.find((s) => s.id === addBookmarkFor);
      return spec ? saveBookmark(spec) : true;
    },
    discard: () => { addBookmarkFor = null; editBmIndex = null; },
    scope: "tab",
  }));

  async function openAddBookmark(spec: PortForward) {
    // A bookmark save in flight closes the form when it lands.
    if (bmSaving) return;
    // Another bookmark's half-typed form would be overwritten: ask first.
    if (bmDirty && !(await confirmLeave(["tab"]))) return;
    addBookmarkFor = spec.id;
    editBmIndex = null;
    newBmName = "";
    newBmInTree = false;
    // Local forwards start from their own address, so the common case
    // is typing a path onto the end rather than the whole URL. A SOCKS
    // proxy has no single address to suggest.
    newBmUrl = spec.kind === "local" ? defaultURL(spec) : "";
    bmBase = bmSnap();
  }

  async function openEditBookmark(spec: PortForward, index: number) {
    const bm = (spec.bookmarks ?? [])[index];
    if (!bm || bmSaving) return;
    if (addBookmarkFor === spec.id && editBmIndex === index) return;
    if (bmDirty && !(await confirmLeave(["tab"]))) return;
    addBookmarkFor = spec.id;
    editBmIndex = index;
    editBmWas = bm;
    newBmName = bm.name;
    newBmUrl = bm.url;
    newBmInTree = !!bm.in_tree;
    bmBase = bmSnap();
  }

  // Locks the bookmark form while it saves: the save closes it when done.
  let bmSaving = $state(false);
  async function saveBookmark(spec: PortForward): Promise<boolean> {
    if (bmSaving || !newBmName.trim() || !newBmUrl.trim()) return false;
    bmSaving = true;
    try {
      return await saveBookmarkNow(spec);
    } finally {
      bmSaving = false;
    }
  }
  async function saveBookmarkNow(spec: PortForward): Promise<boolean> {
    const existing = spec.bookmarks ?? [];
    const entry: ProxyBookmark = { name: newBmName.trim(), url: newBmUrl.trim() };
    if (newBmInTree) entry.in_tree = true;
    // Edit replaces in place; add appends.
    const updated = editBmIndex !== null && editBmWas
      ? replaceBookmark(existing, editBmIndex, editBmWas, entry)
      : [...existing, entry];
    if (!updated) {
      err = "This bookmark was changed or removed meanwhile, nothing was saved.";
      return false;
    }
    try {
      await api.forwardsSetBookmarks(spec.id, updated);
      addBookmarkFor = null;
      editBmIndex = null;
      await reload();
      return true;
    } catch (e: any) {
      err = errMsg(e);
      return false;
    }
  }

  async function toggleInTree(spec: PortForward, index: number) {
    const updated = (spec.bookmarks ?? []).map((bm, i) => {
      if (i !== index) return bm;
      const { in_tree, ...rest } = bm;
      return in_tree ? rest : { ...rest, in_tree: true };
    });
    try {
      await api.forwardsSetBookmarks(spec.id, updated);
      await reload();
    } catch (e: any) {
      err = errMsg(e);
    }
  }

  async function removeBookmark(spec: PortForward, index: number) {
    if (bmSaving) return;
    const editedAt = addBookmarkFor === spec.id && editBmIndex !== null && editBmWas !== null
      ? bookmarkAt(spec.bookmarks ?? [], editBmIndex, editBmWas) : -1;
    const updated = (spec.bookmarks ?? []).filter((_, i) => i !== index);
    bmSaving = true; // no other form in the meantime
    try {
      await api.forwardsSetBookmarks(spec.id, updated);
      // With the index, also when the reload fails.
      loaded = { ...loaded, list: loaded.list.map((s) => (s.id === spec.id ? { ...s, bookmarks: updated } : s)) };
      if (editedAt === index) { // it goes with its form
        addBookmarkFor = null;
        editBmIndex = null;
      } else if (editedAt > index) editBmIndex = editedAt - 1; // two can be the same but for their place
      await reload();
    } catch (e: any) {
      err = errMsg(e);
    } finally {
      bmSaving = false;
    }
  }

  function statusOf(specId: string): ForwardStatus | undefined {
    return active.find((s) => s.id === specId);
  }

  function fmtBytes(n: number): string {
    if (n < 1024) return `${n} B`;
    if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KiB`;
    if (n < 1024 * 1024 * 1024) return `${(n / (1024 * 1024)).toFixed(1)} MiB`;
    return `${(n / (1024 * 1024 * 1024)).toFixed(2)} GiB`;
  }

  async function copyAssignedPort(port: number) {
    try { await copyText(String(port), { label: "Port" }); } catch { /* ignore */ }
  }
</script>

<div class="forwards">
  <header>
    <strong>Port forwards</strong>
    <!-- The open form has its own Cancel; a second one up here read as a
         different action. -->
    {#if !showAdd}<button onclick={openAdd}>+ Add</button>{/if}
  </header>

  {#if tunnel}
    <div class="tunnel-note">
      These forwards run in this connection's tunnel ({tunnel.state === "connected" ? "up" : tunnel.state}), not in a terminal tab. Start and stop here act on the tunnel.
    </div>
  {/if}

  {#if err}
    <div class="err">
      {err}
      {#if freePortFor}
        {@const spec = freePortFor}
        <button class="err-act" onclick={() => startOnFreePort(spec)}>Start on a free port</button>
      {/if}
    </div>
  {/if}

  {#if showAdd}
    <div class="add-form">
      <!-- Locked while Save / Create runs: it resets the form when done, so a
           field typed meanwhile would be lost. -->
      <fieldset class="lock" disabled={fwSaving}>
      {#if editingCatalogFw && fwRec?.can_write}
        <div class="fw-mode" role="radiogroup" aria-label="What Save changes">
          <button type="button" class:active={!fwRecordMode} onclick={() => setFwRecordMode(false)}>My settings</button>
          <button type="button" class:active={fwRecordMode} onclick={() => setFwRecordMode(true)}><IconUsers size={11} /> Catalog record</button>
        </div>
        {#if fwRecordMode}<p class="fw-rec">Save changes this forward for everyone with access to "{fwRec.folder_name}". Your local port, auto start and your own bookmarks stay yours.</p>{/if}
        {#if fwRecordMode && (nKind === "local" || nKind === "dynamic")}
          <div class="rec-bms">
            <span class="rec-bms-title"><IconUsers size={11} /> Shared bookmarks <span class="field-note">everyone with access sees these; http or https addresses only</span></span>
            {#each recBms as b, i (i)}
              <div class="rec-bm">
                <input bind:value={b.name} placeholder="Label" />
                <input class="grow" bind:value={b.url} placeholder="https://..." />
                <button type="button" title="Remove" onclick={() => (recBms = recBms.filter((_, j) => j !== i))}>×</button>
              </div>
            {/each}
            {#if recBms.length < 50}
              <button type="button" class="rec-bm-add" onclick={() => (recBms = [...recBms, { name: "", url: "" }])}>+ Shared bookmark</button>
            {/if}
          </div>
        {/if}
      {:else if !editingForwardId && connection.catalog_id && connWritable}
        <div class="fw-mode" role="radiogroup" aria-label="Where the new forward goes">
          <button type="button" class:active={!addToCatalog} onclick={() => (addToCatalog = false)}>Yours (this machine)</button>
          <button type="button" class:active={addToCatalog} onclick={() => (addToCatalog = true)}><IconUsers size={11} /> In the catalog (everyone)</button>
        </div>
      {/if}
      {#if fwConflict}
        <div class="fw-conflict">
          <p><IconAlertTriangle size={11} /> Someone saved this forward since you opened it.</p>
          {#each fwConflict.plan.conflicts ?? [] as c (c.field)}
            <div class="fw-cf" class:both={c.both}><strong>{c.field}</strong>: yours <code>{c.mine || "(empty)"}</code>, now <code>{c.theirs || "(empty)"}</code>
              {#if c.both}
                <label><input type="radio" name={"fc-" + c.field} checked={fwConflict.input.resolve[c.field] !== "theirs"} onchange={() => { if (fwConflict) fwConflict.input.resolve = { ...fwConflict.input.resolve, [c.field]: "mine" }; }} /> keep yours</label>
                <label><input type="radio" name={"fc-" + c.field} checked={fwConflict.input.resolve[c.field] === "theirs"} onchange={() => { if (fwConflict) fwConflict.input.resolve = { ...fwConflict.input.resolve, [c.field]: "theirs" }; }} /> keep theirs</label>
              {/if}
            </div>
          {/each}
          <div class="fw-cf-actions">
            <button type="button" onclick={() => { fwConflict = null; cancelForm(); void reload(); }}>Discard mine</button>
            <button type="button" class="primary" onclick={() => fwConflict && saveForwardRecord(fwConflict.input)}>Re-apply my changes</button>
          </div>
        </div>
      {/if}
      <label>Kind
        <!-- Kind is immutable once created (it changes the whole listener
             semantics); disabled while editing. -->
        <select bind:value={nKind} disabled={editingForwardId !== null}>
          <option value="local">Local (L) - local listen -> remote target</option>
          <option value="remote">Remote (R) - remote listen -> local target</option>
          <option value="dynamic">Dynamic (D) - SOCKS5 proxy</option>
        </select>
        {#if editingForwardId !== null}
          <span class="field-note">Kind can't be changed - delete and recreate to switch.</span>
        {/if}
      </label>
      <!-- Line 1: the LISTEN/bind side.
           local/dynamic -> bind on THIS machine; remote -> bind on the SERVER. -->
      <div class="row">
        <label class="grow">{nKind === "remote" ? "Remote bind address" : "Local bind address"}
          <input
            bind:value={nLocalAddr}
            disabled={fwLocked}
            oninput={() => (nLocalAddrTouched = true)}
            placeholder="127.0.0.1"
            title={nKind === "remote"
              ? "Where the forward LISTENS on the server. 127.0.0.1 = reachable only from the server itself; 0.0.0.0 exposes it to the server's network."
              : "Where the forward LISTENS on this machine. 127.0.0.1 = this machine only; use your LAN IP or 0.0.0.0 to let other machines reach it."}
          />
        </label>
        <label class="port">{nKind === "remote" ? "Remote bind port" : "Local port"}
          <input type="number" bind:value={nLocalPort} placeholder="0 = auto" />
        </label>
      </div>
      {#if portCheck && (portCheck.in_use || portCheck.reserved || portCheck.saved_on?.length)}
        <div class="port-warn">
          {#if portCheck.reserved}
            <div>Port {nLocalPort} is reserved by Windows (excluded port range).</div>
          {:else if portCheck.holder}
            <div>Port {nLocalPort} is in use right now by {portCheck.holder}.</div>
          {:else if portCheck.in_use}
            <div>Port {nLocalPort} is in use right now by another program.</div>
          {/if}
          {#if portCheck.saved_on?.length}
            <div>Also set on {portCheck.saved_on.join(", ")}.</div>
          {/if}
        </div>
      {/if}
      {#if nKind !== "dynamic"}
        <!-- Line 2: the TARGET side that the listener dials.
             local -> target reached FROM the server; remote -> target on THIS machine. -->
        <div class="row">
          <label class="grow">{nKind === "remote" ? "Local target host" : "Target host"}
            <input
              bind:value={nRemoteHost}
              disabled={fwLocked}
              oninput={() => (nRemoteHostTouched = true)}
              placeholder={nKind === "remote" ? "127.0.0.1" : "127.0.0.1 or db.internal"}
              title={nKind === "remote"
                ? "Where the server's connections are delivered ON THIS machine. 127.0.0.1 = a service on this computer (e.g. a local squid/proxy)."
                : "What to connect to, as seen FROM the server. 127.0.0.1 = a service on the server itself; or a host the server can reach (e.g. db.internal)."}
            />
          </label>
          <label class="port">{nKind === "remote" ? "Local target port" : "Target port"}
            <input type="number" bind:value={nRemotePort} placeholder="5432" disabled={fwLocked} />
          </label>
        </div>
      {/if}
      <label>Description
        <input bind:value={nDesc} disabled={fwLocked} placeholder={nKind === "dynamic" ? "Customer intranet" : nKind === "remote" ? "Package proxy for the server" : "Postgres tunnel"} />
      </label>
      {#if !tunnel || tunnel.single}
        <!-- A tunnel starts every forward, so the flag means nothing there. -->
        <label class="checkbox">
          <input type="checkbox" bind:checked={nAutoStart} />
          <span>Auto-start when this connection connects</span>
        </label>
        {#if editingCatalogFw && suggestedAutoStart && !nAutoStart}
          <p class="fw-hint">The catalog suggests starting this forward automatically. Tick the box above to do so.</p>
        {/if}
      {/if}
      {#if editingForwardId !== null && !fwRecordMode && (nKind === "local" || nKind === "dynamic")}
        <label>Bookmarks open in
          <select bind:value={nBrowserMode}>
            <option value="">
              {nKind === "local" ? "Your browser (default)" : "Isolated profile (default)"}
            </option>
            <option value="system">Your browser - keeps your logins and extensions</option>
            <option value="isolated">Isolated profile - fresh every time</option>
            <option value="persistent">Dedicated profile - separate, but remembers logins</option>
          </select>
        </label>
        <p class="edit-note">
          {#if nKind === "local"}
            A dedicated profile keeps two tunnels to the same software from
            logging each other out.
          {:else}
            Traffic goes through the proxy either way; this only picks whose
            cookies and logins the browser uses.
          {/if}
        </p>
      {/if}
      {#if editingForwardId !== null && statusOf(editingForwardId)?.state === "listening"}
        <p class="edit-note warn">This forward is running - stop and start it again to apply changes.</p>
      {/if}
      <div class="row" style="justify-content: flex-end; gap: 0.4rem;">
        <button onclick={cancelForm}>Cancel</button>
        <button class="primary" onclick={submitForward}>{editingForwardId !== null ? "Save" : "Create"}</button>
      </div>
      </fieldset>
    </div>
  {/if}

  {#if loaded.owner === connection.id && specs.length === 0 && !showAdd}
    <div class="empty">
      No forwards yet. Click <strong>+ Add</strong> to create one.
    </div>
  {:else}
    <ul class="list">
      {#each specs as spec (spec.id)}
        {@const status = statusOf(spec.id)}
        {@const running = status?.state === "listening"}
        {@const liveAddr = (running && status) ? status.local_addr : (spec.local_addr ?? "127.0.0.1")}
        {@const liveSpecPort = spec.local_port ?? 0}
        {@const livePort = (running && status && status.local_port > 0) ? status.local_port : (liveSpecPort > 0 ? liveSpecPort : null)}
        {@const portLabel = livePort ?? (liveSpecPort === 0 ? "auto" : "?")}
        <li class="item">
          <div class="head">
            <span class="kind kind-{spec.kind}">{spec.kind}</span>
            <span class="desc">{spec.description || "(no description)"}</span>
            {#if spec.remote_uuid}
              <span class="badge cat" title="From the catalog: its definition is shared, the local port, auto start and bookmarks are yours"><IconUsers size={10} /> catalog</span>
            {:else if connection.catalog_id}
              <span class="badge own" title="Your own forward on this catalog connection; it stays on this machine">yours</span>
            {/if}
            {#if spec.catalog_state === "removed"}<span class="badge warn" title="Removed from the catalog; kept because you changed it"><IconAlertTriangle size={10} /> removed</span>{/if}
            {#if spec.disabled}<span class="badge off" title="Disabled: it does not start, automatically or by hand">disabled</span>{/if}
            {#if spec.auto_start && (!tunnel || tunnel.single)}<span class="badge">auto</span>{/if}
            {#if !running && reconnecting}
              <span class="dot" style="background: var(--yellow)"></span>
              <span class="status">reconnecting</span>
            {:else}
              <span class="dot" style="background: {running ? 'var(--green)' : 'var(--overlay0)'}"></span>
              <span class="status">{running ? "listening" : "stopped"}</span>
            {/if}
          </div>
          <div class="meta">
            {#if spec.kind === "dynamic"}
              <code>SOCKS5 @ {liveAddr}:{portLabel}</code>
            {:else if spec.kind === "local"}
              <code>{liveAddr}:{portLabel}</code>
              <span class="arrow">→</span>
              <code>{spec.remote_host}:{spec.remote_port}</code>
            {:else}
              <code>remote {liveAddr}:{portLabel}</code>
              <span class="arrow">→</span>
              <code>local {spec.remote_host}:{spec.remote_port}</code>
            {/if}
            {#if running && status && status.local_port > 0 && liveSpecPort === 0}
              <button
                class="copy-port"
                title="Copy {status.local_port} to clipboard"
                onclick={() => copyAssignedPort(status.local_port)}
              >:{status.local_port}</button>
            {/if}
            {#if running && status}
              <span class="bytes">↓ {fmtBytes(status.bytes_in)} · ↑ {fmtBytes(status.bytes_out)}</span>
            {/if}
          </div>
          <div class="actions">
            {#if running}
              <button onclick={() => stopForward(spec)}>Stop</button>
              {#if spec.kind === "dynamic" || spec.kind === "local"}
                <button
                  onclick={() => launchBrowser(spec)}
                  title={spec.kind === "dynamic"
                    ? "Open a custom URL via this proxy"
                    : "Open a URL on this tunnel"}
                  class="iconlbl"><IconGlobe size={12} /> Open URL…</button>
              {/if}
            {:else}
              {#if tunnelStopped}
                <button class="primary" onclick={() => tunnels.start(connection.id)}
                  title="Start this connection's tunnel. Every forward of the connection comes up with it.">
                  Start tunnel
                </button>
              {:else if spec.disabled}
              <button onclick={() => toggleDisabled(spec)} title="Enable this forward">Enable</button>
              {:else}
              <button class="primary" onclick={() => startForward(spec)}
                disabled={connecting || reconnecting}
                title={tunnelSessionId ? "Start this forward in the running tunnel" : activeSession ? "Start this forward" : alone ? "Connect without a terminal and start only this forward" : "Connect to the server and start this forward"}>
                {connecting ? "Connecting…" : activeSession ? "Start" : "Connect & start"}
              </button>
              {/if}
            {/if}
            <button onclick={() => openEditForward(spec)} title="Edit this forward" disabled={fwSaving}>Edit</button>
            {#if spec.remote_uuid}
              {#if !spec.disabled}<button onclick={() => toggleDisabled(spec)} title="Switch this catalog forward off on this machine">Disable</button>{/if}
              {#if connWritable && spec.catalog_state !== "removed"}<button class="danger" onclick={() => deleteForEveryone(spec)} title="Delete it from the catalog for everyone">Delete for everyone</button>{/if}
            {:else}
              <button class="danger" onclick={() => removeForward(spec.id)}>Delete</button>
            {/if}
          </div>
          {#if spec.kind === "dynamic" || spec.kind === "local"}
            <div class="bm-title">Web pages through this tunnel</div>
            <div class="bookmarks">
              {#each sharedBookmarks(spec) as bm (bm.url)}
                <span class="bm-chip bm-shared" title="Shared in the catalog for everyone with access">
                  <button
                    class="bm-launch bm-launch-active"
                    disabled={connecting}
                    title={running ? bm.url : `Connect, start the proxy, and open ${bm.url}`}
                    onclick={() => launchBrowser(spec, bm.url)}
                  ><IconUsers size={10} /> {bm.name}</button>
                </span>
              {/each}
              {#each spec.bookmarks ?? [] as bm, i}
                <span class="bm-chip">
                  <button
                    class="bm-launch bm-launch-active"
                    disabled={connecting}
                    title={running ? bm.url : `Connect, start the proxy, and open ${bm.url}`}
                    onclick={() => launchBrowser(spec, bm.url)}
                  >{bm.name}</button>
                  <button class="bm-pin" class:on={bm.in_tree}
                    title={bm.in_tree ? "Shown under the connection in the tree - click to hide" : "Show under the connection in the tree"}
                    onclick={() => toggleInTree(spec, i)}
                  ><IconBookmark size={11} fill={bm.in_tree ? "currentColor" : "none"} /></button>
                  <button class="bm-edit" title="Edit bookmark" onclick={() => openEditBookmark(spec, i)}>✎</button>
                  <button class="bm-del" title="Remove bookmark" onclick={() => removeBookmark(spec, i)}>×</button>
                </span>
              {/each}
              {#if addBookmarkFor === spec.id}
                <span class="bm-add-form">
                  <fieldset class="lock" disabled={bmSaving}>
                  <input bind:value={newBmName} placeholder="Label" class="bm-input" />
                  <input
                    bind:value={newBmUrl}
                    placeholder={spec.kind === "local" && !spec.local_port ? "http://127.0.0.1:{port}/path" : "https://…"}
                    class="bm-input bm-url"
                  />
                  <label class="bm-tree" title="Show this bookmark under the connection in the tree">
                    <input type="checkbox" bind:checked={newBmInTree} /> Show in tree
                  </label>
                  <button class="bm-save" onclick={() => saveBookmark(spec)}>{editBmIndex !== null ? "Save" : "Add"}</button>
                  <button class="bm-cancel" onclick={() => { addBookmarkFor = null; editBmIndex = null; }}>Cancel</button>
                  </fieldset>
                </span>
                {#if spec.kind === "local" && !spec.local_port}
                  <span class="bm-hint">
                    This tunnel picks its port at start, so keep
                    <code>{"{port}"}</code> in the URL - it is filled in with the
                    real port each time you open the bookmark.
                  </span>
                {/if}
              {:else}
                <button class="bm-new" onclick={() => openAddBookmark(spec)} title="Save a web page that opens through this tunnel">+ Bookmark</button>
                {#if offerSave?.spec === spec.id}
                  {@const url = offerSave.url}
                  <span class="bm-offer">Opened {offerSave.opened} <button class="bm-new" onclick={() => saveOffered(spec, url)}>Save this page</button></span>
                {/if}
              {/if}
            </div>
          {/if}
        </li>
      {/each}
    </ul>
  {/if}

</div>

<style>
  .badge.cat { color: var(--sapphire-text); display: inline-flex; align-items: center; gap: 2px; }
  .badge.own { color: var(--teal-text); }
  .badge.warn { color: var(--yellow-text); display: inline-flex; align-items: center; gap: 2px; }
  .badge.off { color: var(--overlay1, #888); text-decoration: line-through; }
  .fw-hint { margin: 0; font-size: var(--fs-sm); color: var(--sapphire-text); }
  .fw-mode { display: inline-flex; align-self: flex-start; border: 1px solid var(--surface1); border-radius: var(--r-md); overflow: hidden; margin-bottom: 4px; }
  .fw-mode button { border: 0; border-radius: 0; background: transparent; padding: 2px 10px; font-size: var(--fs-sm); display: inline-flex; align-items: center; gap: 4px; }
  .fw-mode button.active { background: color-mix(in srgb, var(--peach) 25%, var(--surface0)); }
  .fw-rec { margin: 0 0 4px; font-size: var(--fs-sm); color: var(--peach-text); }
  .rec-bms { display: flex; flex-direction: column; gap: 4px; margin-bottom: 6px; }
  .rec-bms-title { font-size: var(--fs-sm); display: inline-flex; align-items: center; gap: 4px; flex-wrap: wrap; }
  .rec-bm { display: flex; gap: 4px; align-items: center; }
  .rec-bm .grow { flex: 1; min-width: 0; }
  .rec-bm-add { align-self: flex-start; }
  .bm-shared .bm-launch { display: inline-flex; align-items: center; gap: 3px; }
  .fw-conflict { border: 1px solid color-mix(in srgb, var(--yellow) 55%, var(--surface1)); border-radius: var(--r-md); padding: 4px 8px; font-size: var(--fs-sm); margin-bottom: 6px; }
  .fw-conflict p { margin: 0 0 4px; color: var(--yellow-text); }
  .fw-cf { display: flex; flex-wrap: wrap; gap: 6px; align-items: center; }
  .fw-cf.both strong { color: var(--yellow-text); }
  .fw-cf-actions { display: flex; justify-content: flex-end; gap: 6px; margin-top: 4px; }
  /* A catalog forward's own fields: visibly locked, not just greyed. */
  input:disabled { background: repeating-linear-gradient(135deg, transparent 0 6px, color-mix(in srgb, var(--border, #333) 35%, transparent) 6px 7px); cursor: not-allowed; }

  .forwards {
    margin-top: 0.5rem;
  }
  header {
    /* `+ Add` used to live at the far right (justify-content:
       space-between). On a wide window the gap was huge - easier to
       keep label and action close. */
    display: flex; align-items: center; gap: 0.6rem;
    margin-bottom: 0.5rem;
  }
  header strong {
    font-size: var(--fs-sm); text-transform: uppercase;
    color: var(--subtext0); letter-spacing: 0.04em;
  }
  .port-warn {
    font-size: var(--fs-sm);
    color: var(--tint-text, var(--peach-text));
    background: color-mix(in srgb, var(--peach) 10%, transparent);
    border-radius: var(--r-sm);
    padding: 0.3rem 0.5rem;
  }
  .err-act {
    margin-left: 0.5rem;
    font-size: var(--fs-sm);
  }
  .err {
    color: var(--red-text); background: var(--crust);
    padding: 0.5rem 0.7rem; border-radius: var(--r-sm);
    border-left: 3px solid var(--red); font-size: var(--fs-sm);
    margin: 0.5rem 0;
  }
  .tunnel-note {
    color: var(--subtext0);
    font-size: var(--fs-sm);
    margin: 0.2rem 0 0.5rem;
  }
  .empty {
    color: var(--overlay0); padding: 0.6rem 0;
    font-size: var(--fs-sm);
  }
  .field-note {
    display: block; margin-top: 0.15rem;
    font-size: var(--fs-xs); color: var(--overlay1, var(--subtext0));
    line-height: 1.3;
  }
  .edit-note {
    margin: 0.2rem 0 0; font-size: var(--fs-sm); color: var(--subtext0);
  }
  .edit-note.warn { color: var(--peach-text); }
  .lock { display: contents; border: 0; padding: 0; margin: 0; min-width: 0; }
  .add-form {
    background: var(--crust);
    border: 1px solid var(--surface0);
    border-radius: var(--r-sm);
    padding: 0.7rem 0.85rem;
    margin-bottom: 0.6rem;
    display: flex; flex-direction: column; gap: 0.5rem;
  }
  .row { display: flex; gap: 0.5rem; }
  .grow { flex: 1; }
  .port { width: 7rem; }
  label {
    display: flex; flex-direction: column; gap: 0.2rem;
    font-size: var(--fs-sm); color: var(--subtext0);
  }
  label.checkbox {
    flex-direction: row; align-items: center; gap: 0.45rem;
  }
  label.checkbox input { width: auto; margin: 0; }
  input, select {
    background: var(--mantle); color: var(--text);
    border: 1px solid var(--surface0); border-radius: var(--r-sm);
    padding: 0.3rem 0.45rem; font: inherit;
    font-size: var(--fs-sm);
  }
  input:focus, select:focus {
    outline: 1px solid var(--blue); border-color: var(--blue);
  }
  ul.list { list-style: none; margin: 0; padding: 0; display: flex; flex-direction: column; gap: 0.4rem; }
  .item {
    background: var(--crust); border-left: 3px solid var(--surface0);
    padding: 0.5rem 0.7rem;
    border-radius: var(--r-sm);
    display: flex; flex-direction: column; gap: 0.3rem;
  }
  .head { display: flex; align-items: center; gap: 0.4rem; flex-wrap: wrap; }
  .kind {
    font-size: var(--fs-xs); padding: 0.05rem 0.4rem;
    border-radius: var(--r-sm); text-transform: uppercase;
    letter-spacing: 0.04em;
  }
  .kind-local { background: var(--surface1); color: var(--tint-text, var(--blue-text)); }
  .kind-remote { background: var(--surface1); color: var(--tint-text, var(--yellow-text)); }
  .kind-dynamic { background: var(--surface1); color: var(--tint-text, var(--mauve-text)); }
  .desc { flex: 1; font-weight: 500; }
  .badge {
    font-size: var(--fs-xs); background: var(--surface0);
    padding: 0.05rem 0.3rem; border-radius: var(--r-sm); color: var(--subtext0);
  }
  .dot { width: 7px; height: 7px; border-radius: 50%; }
  .status { font-size: var(--fs-xs); color: var(--subtext0); }
  .meta {
    display: flex; align-items: center; gap: 0.5rem;
    font-size: var(--fs-sm); color: var(--subtext0);
    flex-wrap: wrap;
  }
  code {
    background: var(--mantle); padding: 0.05rem 0.35rem;
    border-radius: var(--r-sm); font-size: var(--fs-sm);
  }
  .arrow { color: var(--overlay0); }
  .bytes { color: var(--overlay0); font-size: var(--fs-xs); margin-left: auto; }
  .copy-port {
    background: var(--surface0);
    color: var(--teal-text);
    border: 1px solid var(--surface1);
    border-radius: var(--r-sm);
    padding: 0.1rem 0.45rem;
    font-size: var(--fs-xs);
    font-family: ui-monospace, monospace;
    cursor: pointer;
  }
  .copy-port:hover { background: var(--surface1); color: var(--text); }
  .actions { display: flex; gap: 0.4rem; margin-top: 0.2rem; }
  button {
    background: var(--surface0); color: var(--text); border: 0;
    padding: 0.3rem 0.7rem; border-radius: var(--r-sm);
    cursor: pointer; font: inherit; font-size: var(--fs-sm);
  }
  button:hover:not(:disabled) { background: var(--surface1); }
  button:disabled { opacity: 0.4; cursor: not-allowed; }
  button.primary { background: var(--primary); color: var(--on-accent); font-weight: 600; }
  button.primary:hover:not(:disabled) { background: var(--primary-hover); }
  button.danger { background: transparent; color: var(--red-text); }
  button.danger:hover { background: var(--red); color: var(--on-accent); }

  /* ---- proxy bookmarks ---- */
  .bm-title { margin-top: 0.45rem; color: var(--subtext0); font-size: var(--fs-xs); }
  .bm-offer { display: inline-flex; align-items: center; gap: 0.35rem; color: var(--subtext0); font-size: var(--fs-xs); }
  .bookmarks {
    display: flex; flex-wrap: wrap; gap: 0.3rem;
    margin-top: 0.25rem;
  }
  .bm-chip {
    display: inline-flex; align-items: center;
    background: var(--mantle); border: 1px solid var(--surface0);
    border-radius: var(--r-sm); overflow: hidden;
  }
  .bm-launch {
    background: transparent; border: 0; color: var(--mauve-text);
    padding: 0.2rem 0.5rem; font: inherit; font-size: var(--fs-sm);
    cursor: pointer; white-space: nowrap;
  }
  .bm-launch:disabled { color: var(--surface1); cursor: not-allowed; }
  /* Theme-aware hover: a subtle raised surface that's light-grey in the
     light theme and dark-grey in dark, with the mauve label kept (was a
     hardcoded #d4b0ff that turned unreadable on the light theme's pale
     background). */
  .bm-launch-active:hover:not(:disabled) {
    background: var(--surface0);
    color: var(--mauve-text);
  }
  .bm-edit {
    background: transparent; border: 0; border-left: 1px solid var(--surface0);
    color: var(--overlay0); padding: 0.2rem 0.35rem;
    font: inherit; font-size: var(--fs-sm); cursor: pointer; line-height: 1;
  }
  .bm-edit:hover { color: var(--blue-text); }
  .bm-pin {
    display: inline-flex; align-items: center;
    background: transparent; border: 0; border-left: 1px solid var(--surface0);
    color: var(--overlay0); padding: 0.2rem 0.35rem; cursor: pointer; line-height: 1;
  }
  .bm-pin:hover, .bm-pin.on { color: var(--mauve-text); }
  .bm-tree {
    /* Row: the component's plain label stacks its text over the field. */
    display: inline-flex; flex-direction: row; align-items: center; gap: 0.35rem;
    font-size: var(--fs-sm); color: var(--subtext0); white-space: nowrap; cursor: pointer;
  }
  .bm-tree input { margin: 0; padding: 0; }
  .bm-del {
    background: transparent; border: 0; border-left: 1px solid var(--surface0);
    color: var(--overlay0); padding: 0.2rem 0.35rem;
    font: inherit; font-size: var(--fs-sm); cursor: pointer; line-height: 1;
  }
  .bm-del:hover { color: var(--red-text); }
  .bm-add-form {
    display: inline-flex; flex-wrap: wrap; align-items: center; gap: 0.35rem 0.6rem;
    background: var(--mantle); border: 1px solid var(--surface1);
    border-radius: var(--r-sm); padding: 0.3rem 0.5rem;
  }
  .bm-input {
    background: transparent; border: 0; border-bottom: 1px solid var(--surface0);
    color: var(--text); font: inherit; font-size: var(--fs-sm);
    padding: 0.1rem 0.2rem; width: 6rem; outline: none;
  }
  /* Wide enough for a prefilled http://127.0.0.1:{port}/path without
     the user having to scroll inside the field to see what they typed. */
  .bm-url { width: 16rem; }
  .bm-save, .bm-cancel {
    background: var(--surface0); color: var(--text); border: 0;
    padding: 0.2rem 0.6rem; border-radius: var(--r-sm);
    font: inherit; font-size: var(--fs-sm); line-height: 1.3; cursor: pointer;
  }
  .bm-save { color: var(--green-text); font-weight: 600; }
  /* The two belong together; the row's gap is wider. */
  .bm-cancel { margin-left: -0.3rem; background: transparent; color: var(--subtext0); }
  .bm-save:hover, .bm-cancel:hover { background: var(--surface1); }
  .bm-new {
    background: transparent; border: 1px dashed var(--surface1);
    color: var(--overlay0); padding: 0.2rem 0.5rem; border-radius: var(--r-sm);
    font: inherit; font-size: var(--fs-sm); cursor: pointer;
  }
  .bm-new:hover { border-color: var(--mauve); color: var(--mauve-text); }
  .bm-hint {
    display: block; width: 100%;
    color: var(--overlay0); font-size: var(--fs-xs);
    margin-top: 0.25rem;
  }
  .bm-hint code {
    background: var(--surface0); color: var(--text);
    padding: 0 0.2rem; border-radius: var(--r-sm);
  }
  .iconlbl { display: inline-flex; align-items: center; gap: 0.25rem; }
</style>
