<script lang="ts" module>
  // An app-level command surfaced in the palette. Supplied by
  // App.svelte (the actions close over App state - settings view,
  // local shell opener, vault lock flow). Workspace-open actions are
  // built inside the palette from the workspaces store.
  export interface PaletteAction {
    id: string;
    title: string;
    hint?: string; // verb shown on the ↵ hint, default "run"
    keywords?: string[];
    run: () => void | Promise<void>;
  }
</script>

<script lang="ts">
  import { askOpen } from "./askOpen";
  import { openTogether } from "./openTogether";
  import { forwardBookmarks } from "./forwardBookmarks";
  import { tree, selection, sessions, paneTabs, view } from "./stores.svelte";
  import { catalogs } from "./catalog.svelte";
  import { connectionActions, withTakeover } from "./connectionActions.svelte";
  import { api } from "./api";
  import { fuzzyMatch, highlightSegments, type FuzzyMatch } from "./fuzzy";
  import { clickOutside } from "./clickOutside";
  import { enterSet } from "./paletteMarks";
  import type { Folder, Connection, PortForward, ForwardStatus, ProxyBookmark, TerminalSession } from "./api";
  import { IconFolder, IconHost, IconTunnel, IconExternalLink, IconAction, IconWorkspace, dynamicEntryIcon, IconTerminal, IconPlay } from "./iconMap";
  import { treeSessions, dynOwner } from "./treeSessions.svelte";
  import Icon from "./Icon.svelte";
  import { showConfirm } from "./confirmModal.svelte.ts";
  import { toast } from "./toast.svelte.ts";
  import { errMsg } from "./connectErrors";
  import { claimKeyboard } from "./paneFocus";
  import { workspaces } from "./workspaces.svelte";
  import { quickConnect } from "./quickConnect.svelte";
  import { openBookmark, sessionFor } from "./treeBookmarks.svelte";
  import type { Component } from "svelte";

  interface Props {
    onClose: () => void;
    actions?: PaletteAction[];
  }
  let { onClose, actions = [] }: Props = $props();

  // Refresh the workspace list once per palette open so "Open
  // workspace: X" rows reflect reality.
  $effect(() => {
    workspaces.load().catch(() => {});
  });

  // Pre-fetch dynamic-inventory entries when the palette opens so a
  // typed query can match VMs in dynamic folders that haven't been
  // expanded yet in the tree. Idempotent - only fetches folders
  // whose entries aren't already cached.
  $effect(() => {
    for (const id of Object.keys(tree.dynamicFolders)) {
      if (!tree.dynamicEntries[id]) {
        tree.loadDynamicEntries(id);
      }
    }
  });

  // Pre-fetch all port-forwards + currently running ones so the
  // palette can offer tunnel toggles and bookmark launchers across
  // every connection in a single IPC pair. Refreshed once at open
  // time only - we don't poll inside the modal; the user closes and
  // reopens for fresh state, same as for the rest of the index.
  let allForwards = $state<PortForward[]>([]);
  let runningForwardIds = $state<Set<string>>(new Set());
  $effect(() => {
    (async () => {
      try {
        allForwards = (await api.forwardsListAll()) ?? [];
      } catch { allForwards = []; }
      try {
        const live = (await api.forwardsActive("")) ?? [];
        runningForwardIds = new Set(
          live.filter((f: ForwardStatus) => f.state === "listening").map((f) => f.id),
        );
      } catch { runningForwardIds = new Set(); }
    })();
  });

  let query = $state("");
  let activeIdx = $state(0);

  // Multi-select. Hosts only: opening five at once is a real workflow,
  // whereas "run five actions" or "jump to five tabs" is not.
  //
  // Both saved connections and dynamic-inventory entries qualify - they
  // look identical in the list, so marking one and not the other would be
  // an invisible distinction. They dial through completely different
  // calls, though, so a mark records which it is rather than just an id.
  //
  // Keyed by id rather than row index: indices shift as the query is
  // retyped, and the point of marking is collecting hosts across several
  // different searches.
  type Mark =
    | { kind: "connection"; id: string; name: string }
    | { kind: "dynamic"; id: string; name: string; folderId: string; entryId: string; hostname: string; status: string };

  let marks = $state<Mark[]>([]);
  const markedSet = $derived(new Set(marks.map((m) => m.id)));

  function markFor(r: Result): Mark | null {
    if (r.entry.kind === "connection") {
      return { kind: "connection", id: r.entry.conn.id, name: r.entry.conn.name };
    }
    if (r.entry.kind === "dynamic_entry") {
      const e = r.entry;
      return {
        kind: "dynamic",
        id: `dyn:${e.folderId}:${e.entryId}`,
        name: e.name,
        folderId: e.folderId,
        entryId: e.entryId,
        hostname: e.hostname,
        status: e.status,
      };
    }
    return null;
  }

  function markableId(r: Result): string | null {
    return markFor(r)?.id ?? null;
  }

  function toggleMark(r: Result) {
    const m = markFor(r);
    if (!m) return;
    marks = marks.some((x) => x.id === m.id)
      ? marks.filter((x) => x.id !== m.id)
      : [...marks, m];
    // Back to the search box with the query selected: the next host is
    // typed straight over it, while the current results stay up for
    // marking more of them. Without this a Ctrl-click left focus on the
    // row, so typing went nowhere and Enter fired on the row as well as
    // on the palette.
    queueMicrotask(() => {
      inputEl?.focus();
      inputEl?.select();
    });
  }
  let inputEl: HTMLInputElement | undefined = $state();
  let listEl: HTMLDivElement | undefined = $state();

  // Build the searchable index: every folder + connection with a
  // human-readable label that includes its folder path. Recompute when the
  // tree changes (rarely during the modal's lifetime, but cheap regardless).
  type Entry =
    | {
        kind: "open_tab";
        tabId: string;
        label: string;
        haystacks: string[];
      }
    | { kind: "folder"; folder: Folder; label: string; haystacks: string[] }
    | { kind: "connection"; conn: Connection; label: string; haystacks: string[] }
    | {
        // A session / launcher row under a connection (tmux session or a
        // launcher with its own user, directory, command). Enter opens it
        // the way the tree does: back to its tab when one is on it.
        kind: "session";
        row: TerminalSession;
        conn: Connection;
        label: string;
        haystacks: string[];
      }
    | {
        kind: "dynamic_entry";
        folderId: string;
        entryId: string;
        name: string;
        hostname: string;
        status: string;
        // Provider entry kind ("host" / "server" / "guest_vm" /
        // "guest_lxc"). Drives the row icon so VM / LXC / host
        // each get the right visual.
        entryKind: string;
        tags: string[];
        label: string;
        haystacks: string[];
      }
    | {
        // Port-forward toggle. Carries the spec + the cached running
        // status (refreshed when the palette opens) so the row can
        // render the correct verb and ↵-hint without an extra IPC.
        kind: "forward";
        spec: PortForward;
        running: boolean;
        label: string;
        haystacks: string[];
      }
    | {
        // Bookmark open. Belongs to a specific forward; we need the
        // forward id so SshLaunchBrowser routes through the right
        // SOCKS5 listener (dynamic) or applies the right browser
        // profile (local). `running` mirrors the parent forward's
        // state - if false, the action will start it first (same UX as
        // TunnelPopover).
        kind: "bookmark";
        spec: PortForward;
        bookmark: ProxyBookmark;
        running: boolean;
        label: string;
        haystacks: string[];
      }
    | {
        // App command (open settings, lock vault, ...) or a
        // workspace-open. `workspace` only switches the row icon.
        kind: "action";
        action: PaletteAction;
        workspace: boolean;
        label: string;
        haystacks: string[];
      };

  const entries = $derived<Entry[]>(buildIndex());

  function buildIndex(): Entry[] {
    const out: Entry[] = [];
    // Open tabs go in first: with a lot of sessions up, searching for a host
    // name usually means "switch to the tab I already have", not "open a
    // second one". Matching on the session's host as well as the tab title
    // keeps a renamed or grouped tab findable.
    for (const t of paneTabs.tabs) {
      const sids = tabSessionIds(t.tabId);
      const hosts = sids
        .map((sid) => sessions.tabs.find((x) => x.sessionId === sid))
        .filter((x): x is NonNullable<typeof x> => !!x);
      out.push({
        kind: "open_tab",
        tabId: t.tabId,
        label: t.title,
        haystacks: [
          t.title,
          t.groupName ?? "",
          ...hosts.map((h) => h.name),
          ...hosts.map((h) => h.hostname),
        ].filter(Boolean),
      });
    }
    for (const f of tree.folders) {
      const path = folderPath(f.id);
      out.push({
        kind: "folder",
        folder: f,
        label: path || f.name,
        haystacks: [path || f.name, f.name],
      });
    }
    for (const c of tree.connections) {
      // Copies Match parked in "Matched to <catalog>" duplicate the catalog
      // rows; the folder itself stays findable.
      if (catalogs.inMatchPark(c.folder_id)) continue;
      const folderPathStr = c.folder_id ? folderPath(c.folder_id) : "";
      const label = folderPathStr ? `${folderPathStr} / ${c.name}` : c.name;
      const haystacks = [c.name, c.hostname ?? "", folderPathStr, ...(c.tags ?? [])];
      out.push({ kind: "connection", conn: c, label, haystacks });
    }
    // Session rows: findable by their own name and by the connection's.
    for (const [connId, rows] of treeSessions.byConn) {
      const c = tree.connections.find((x) => x.id === connId);
      if (!c || catalogs.inMatchPark(c.folder_id)) continue;
      for (const row of rows) {
        out.push({
          kind: "session",
          row,
          conn: c,
          label: `${c.name} / ${row.name}`,
          haystacks: [row.name, c.name, c.hostname ?? "", row.command, row.persistent ? "tmux session" : "launcher"].filter(Boolean),
        });
      }
    }
    // Dynamic-inventory entries: every cached child of every dynamic
    // folder. Indexed by `folder path / entry name` so they sort
    // alongside regular connections in the same namespace.
    for (const [folderId, entries] of Object.entries(tree.dynamicEntries)) {
      const folderPathStr = folderPath(folderId);
      for (const e of entries) {
        const label = folderPathStr ? `${folderPathStr} / ${e.name}` : e.name;
        const tags = e.tags ?? [];
        out.push({
          kind: "dynamic_entry",
          folderId,
          entryId: e.id,
          name: e.name,
          hostname: e.hostname,
          status: e.status,
          entryKind: e.kind,
          tags,
          label,
          haystacks: [e.name, e.hostname, folderPathStr, ...tags],
        });
      }
    }
    // Port-forward toggles + their bookmarks. We render the parent
    // connection name in the label so the user can disambiguate
    // "Postgres tunnel" rows that exist on multiple bastions.
    for (const f of allForwards) {
      // The owner: a saved connection or an inventory host ("dyn:<entry id>").
      const conn = tree.connections.find((c) => c.id === f.connection_id) ?? dynOwner(f.connection_id);
      const connName = conn?.name ?? f.connection_id;
      const desc = f.description || forwardSpecSummary(f);
      const label = `${connName} · ${desc}`;
      const haystacks = [desc, connName, conn?.hostname ?? "", "tunnel", "forward"];
      out.push({
        kind: "forward",
        spec: f,
        running: runningForwardIds.has(f.id),
        label,
        haystacks,
      });
      if (f.kind === "dynamic" || f.kind === "local") {
        for (const bm of forwardBookmarks(f)) {
          out.push({
            kind: "bookmark",
            spec: f,
            bookmark: bm,
            running: runningForwardIds.has(f.id),
            label: `${connName} · ${bm.name || bm.url}`,
            haystacks: [bm.name ?? "", bm.url, connName, "bookmark", "browser"],
          });
        }
      }
    }
    // App commands (from App.svelte) + workspace-open rows. Hidden on
    // an empty query like forwards/bookmarks; a leading ">" narrows
    // the palette to just these.
    for (const a of actions) {
      out.push({
        kind: "action",
        action: a,
        workspace: false,
        label: a.title,
        haystacks: [a.title, ...(a.keywords ?? [])],
      });
    }
    out.push({
      kind: "action",
      workspace: false,
      action: { id: "quick-connect", title: "Quick connect...", hint: "open", run: () => quickConnect.show() },
      label: "Quick connect...",
      haystacks: ["quick connect", "ssh", "adhoc", "temporary"],
    });
    for (const w of workspaces.list) {
      out.push({
        kind: "action",
        workspace: true,
        action: {
          id: "workspace:" + w.id,
          title: `Open workspace: ${w.name}`,
          hint: "open",
          run: async () => {
            try {
              await workspaces.open(w.id);
              view.setTab("terminal");
            } catch (e: any) {
              toast.err(`Open workspace failed: ${e?.message ?? String(e)}`);
            }
          },
        },
        label: `Open workspace: ${w.name}`,
        haystacks: [w.name, "workspace"],
      });
    }
    return out;
  }

  function forwardSpecSummary(f: PortForward): string {
    if (f.kind === "dynamic") return `SOCKS5 :${f.local_port ?? "?"}`;
    const dir = f.kind === "local" ? "L" : "R";
    return `${dir} ${f.local_port ?? "?"} → ${f.remote_host ?? "?"}:${f.remote_port ?? "?"}`;
  }

  // Session ids in a tab's pane tree.
  function tabSessionIds(tabId: string): string[] {
    const tab = paneTabs.tabs.find((t) => t.tabId === tabId);
    if (!tab) return [];
    const ids: string[] = [];
    const walk = (n: typeof tab.root) => {
      if (n.kind === "pane") ids.push(n.sessionId);
      else { walk(n.a); walk(n.b); }
    };
    walk(tab.root);
    return ids;
  }

  function folderPath(folderId: string | null): string {
    if (!folderId) return "";
    const segs: string[] = [];
    let cur: Folder | null = tree.folderById(folderId);
    let guard = 0;
    while (cur && guard++ < 100) {
      segs.unshift(cur.name);
      cur = cur.parent_id ? tree.folderById(cur.parent_id) : null;
    }
    return segs.join(" / ");
  }

  // Match each entry. Score is the BEST score across its haystacks; we keep
  // the positions from that best haystack for highlighting the label.
  interface Result {
    entry: Entry;
    score: number;
    matchAgainst: string;
    positions: number[];
  }

  const results = $derived<Result[]>(rank(query));

  function rank(q: string): Result[] {
    // ">" prefix narrows the palette to commands only (VS Code
    // convention). The rest of the query fuzzy-matches within them.
    let pool = entries;
    let actionsOnly = false;
    if (q.trimStart().startsWith(">")) {
      actionsOnly = true;
      pool = entries.filter((e) => e.kind === "action");
      q = q.trimStart().slice(1).trim();
    }
    if (!q) {
      // Empty query: just show first ~50 entries in their natural order, with
      // connections first because they're the usual target. Forwards /
      // bookmarks / commands are excluded from the empty view - they'd
      // swamp the list, and the user will type (or ">") to find them.
      const list: Entry[] = actionsOnly
        ? pool.slice(0, 50)
        : [
            // Open tabs lead the empty view: with many sessions up, the
            // palette is most often used to get back to one.
            ...pool.filter((e) => e.kind === "open_tab"),
            // Few, and made on purpose: ahead of the connection list.
            ...pool.filter((e) => e.kind === "session"),
            ...pool.filter((e) => e.kind === "connection"),
            ...pool.filter((e) => e.kind === "dynamic_entry"),
            ...pool.filter((e) => e.kind === "folder"),
          ].slice(0, 50);
      return list.map((e) => ({
        entry: e,
        score: 0,
        matchAgainst: e.label,
        positions: [],
      }));
    }
    const out: Result[] = [];
    for (const e of pool) {
      let best: { score: number; matchAgainst: string; positions: number[] } | null = null;
      // Also try the merged label as a haystack so "production/web" matches.
      const tryHaystacks = [e.label, ...e.haystacks];
      for (const h of tryHaystacks) {
        if (!h) continue;
        const m: FuzzyMatch | null = fuzzyMatch(q, h);
        if (!m) continue;
        if (best === null || m.score < best.score) {
          best = { score: m.score, matchAgainst: h, positions: m.positions };
        }
      }
      if (best !== null) {
        // Connections + dynamic entries get a small score bonus so
        // they outrank folders on similar scores - the user usually
        // wants to act on a host, not navigate to a folder. Forwards
        // and bookmarks get a small penalty so a query that matches
        // both a host and a tunnel description doesn't surface the
        // tunnel first.
        let bonus = 0;
        // An already-open tab outranks connecting to the same host again -
        // the usual intent when a name matches both.
        if (e.kind === "open_tab") bonus = -1;
        else if (e.kind === "connection" || e.kind === "dynamic_entry" || e.kind === "session") bonus = -0.5;
        else if (e.kind === "forward" || e.kind === "bookmark" || e.kind === "action") bonus = 0.5;
        out.push({
          entry: e,
          score: best.score + bonus,
          matchAgainst: best.matchAgainst,
          positions: best.positions,
        });
      }
    }
    out.sort((a, b) => a.score - b.score);
    // "root@10.0.0.5" or "admin@host:2222" reads as an address, not a search:
    // offer a quick connect to exactly that, first.
    const typed = q.trim();
    if (!actionsOnly && /^[^\s@]+@[^\s@]+$/.test(typed)) {
      out.unshift({
        entry: {
          kind: "action",
          workspace: false,
          action: { id: "quick-connect-typed", title: `Quick connect to ${typed}`, hint: "open", run: () => quickConnect.show(typed) },
          label: `Quick connect to ${typed}`,
          haystacks: [],
        },
        score: -100,
        matchAgainst: `Quick connect to ${typed}`,
        positions: [],
      });
    }
    return out.slice(0, 50);
  }

  // Reset active index whenever results change. Marks deliberately
  // survive: the point of marking is to collect hosts across several
  // different searches.
  $effect(() => {
    void results.length;
    activeIdx = 0;
  });

  // Enter on the row under the cursor would add it to the marked set: the
  // footer says so.
  const activeAdds = $derived.by(() => {
    if (marks.length === 0) return false;
    const r = results[activeIdx];
    const m = r ? markFor(r) : null;
    return m !== null && !marks.some((x) => x.id === m.id);
  });

  // One choice per palette: a second Enter (a double press, or a key
  // repeat) before the palette unmounts must not dial again.
  let chosen = false;
  let selecting = $state(false);

  async function chooseResult(r: Result) {
    if (chosen) return;
    chosen = true;
    // With hosts marked, Enter on a host opens the marked set plus that
    // host when it is not marked yet: marking two and then picking a third
    // means "open those three". Checked before the per-kind branches
    // below, or a marked dynamic entry would dial itself alone through its
    // own path.
    if (marks.length > 0 && markFor(r) !== null) {
      const set = enterSet(marks, markFor(r));
      onClose();
      queueMicrotask(() => void connectMany(set));
      return;
    }
    if (r.entry.kind === "open_tab") {
      // Jumping to a hidden tab has to unhide it first - activating a tab the
      // bar does not show would leave the user on a terminal with no way back.
      paneTabs.setHidden(r.entry.tabId, false);
      paneTabs.activateTab(r.entry.tabId);
      view.setTab("terminal");
      onClose();
      return;
    }
    if (r.entry.kind === "action") {
      const a = r.entry.action;
      onClose();
      queueMicrotask(() => {
        Promise.resolve(a.run()).catch((e: any) => {
          toast.err(`${a.title} failed: ${e?.message ?? String(e)}`);
        });
      });
      return;
    }
    if (r.entry.kind === "folder") {
      // On Stay in the unsaved prompt the palette stays open and usable;
      // the prompt's buttons are outside the palette, so outside clicks do
      // not close it meanwhile.
      selecting = true;
      let ok: boolean;
      try {
        ok = await selection.select({ kind: "folder", id: r.entry.folder.id });
      } finally {
        selecting = false;
      }
      if (!ok) {
        chosen = false;
        return;
      }
      view.setTab("connections");
      onClose();
      return;
    }
    if (r.entry.kind === "dynamic_entry") {
      const e = r.entry;
      // Refused by the backend too; said here as the hint, like a
      // disabled connection, instead of a "Connect failed" error.
      if (tree.isDynamicEntryDisabled(e.folderId, e.entryId)) {
        onClose();
        toast.info(tree.dynamicDisabledHint(e.name, e.folderId), 5000);
        return;
      }
      onClose();
      queueMicrotask(async () => {
        if (e.status === "stopped") {
          const ok = await showConfirm({
            title: "Host is stopped",
            message: `${e.name} is stopped in the provider.\n\nConnect anyway?`,
            okLabel: "Connect",
          });
          if (!ok) return;
        }
        if (!(await askOpen(["dyn:" + e.entryId]))) return;
        try {
          const out = await withTakeover(() => api.sshConnectDynamic(e.folderId, e.entryId));
          if (!out.ok && out.cancelled) return;
          if (!out.ok) throw out.error;
          const res = out.value;
          sessions.add({
            sessionId: res.session_id,
            connectionId: "dyn:" + e.entryId,
            name: e.name,
            hostname: e.hostname,
            status: "connected",
          });
          paneTabs.addTab(res.session_id, e.name);
          view.setTab("terminal");
        } catch (err: any) {
          toast.err(`Connect failed: ${err?.message ?? String(err)}`);
        }
      });
      return;
    }
    if (r.entry.kind === "forward") {
      const spec = r.entry.spec;
      const running = r.entry.running;
      if (spec.disabled && !running) {
        chosen = false; // the palette stays open: another pick must work
        toast.info(`${spec.description || "This forward"} is disabled - enable it in its Forwards`, 5000);
        return;
      }
      onClose();
      queueMicrotask(async () => {
        try {
          if (running) {
            await api.forwardsStop(spec.id);
          } else {
            const sid = await sessionFor(spec.connection_id);
            if (!sid) return;
            await api.forwardsStart(spec.id, sid);
          }
        } catch (e) {
          toast.err(`Tunnel ${running ? "stop" : "start"} failed: ${errMsg(e)}`);
        }
      });
      return;
    }
    if (r.entry.kind === "session") {
      const row = r.entry.row;
      onClose();
      queueMicrotask(() => void treeSessions.open(row));
      return;
    }
    if (r.entry.kind === "bookmark") {
      const spec = r.entry.spec;
      const bm = r.entry.bookmark;
      const running = r.entry.running;
      // A bookmark needs its forward: a disabled one would not start.
      if (spec.disabled && !running) {
        chosen = false;
        toast.info(`${spec.description || "This forward"} is disabled - enable it in its Forwards`, 5000);
        return;
      }
      onClose();
      queueMicrotask(() => void openBookmark(spec, bm, running));
      return;
    }
    // Connection: connect immediately (the whole point of the palette).
    // Route through connectDefault so local-shell and VNC-default
    // connections do the right thing (not a blind SSH dial).
    const c = r.entry.conn;
    onClose();
    queueMicrotask(() => void connectMany([{ kind: "connection", id: c.id, name: c.name }]));
  }

  // Connect a set of connections one after another.
  //
  // Sequential, not parallel: each dial may need the vault unlocking, a
  // host-key decision or a password, and those are modal. Firing them at
  // once would stack prompts from different hosts on top of each other
  // with no way to tell which belongs to which.
  //
  // One failure does not stop the rest - the point of opening five hosts
  // is the four that are up. Failures are collected into a single toast
  // rather than one per host, which on a bad subnet would bury the screen.
  async function connectMany(set: Mark[]) {
    // One question for the whole set; a disabled one is not opened anyway.
    const id = (m: Mark) => (m.kind === "connection" ? m.id : "dyn:" + m.entryId);
    const asked = new Set(set
      .filter((m) => (m.kind === "connection" ? !tree.sessionDisabledHint(m.id, m.name) : !tree.isDynamicEntryDisabled(m.folderId, m.entryId)))
      .map(id));
    if (!(await askOpen([...asked]))) return;
    // One enabled only since then was not part of the question.
    await openTogether([...asked], () => connectSet(set, (m) => asked.has(id(m))));
  }

  async function connectSet(set: Mark[], asked: (m: Mark) => boolean) {
    const failed: string[] = [];
    // Disabled hosts are not dialled and are not failures: one gets the
    // tree's hint (where to enable it), several one line naming them.
    const off: { name: string; hint: string }[] = [];
    let opened = false;
    for (const m of set) {
      const hint = m.kind === "connection"
        ? tree.sessionDisabledHint(m.id, m.name)
        : tree.isDynamicEntryDisabled(m.folderId, m.entryId) ? tree.dynamicDisabledHint(m.name, m.folderId) : null;
      if (hint) {
        off.push({ name: m.name, hint });
        continue;
      }
      if (m.kind === "connection") {
        if (!asked(m) && !(await askOpen([m.id]))) continue;
        const ok = await connectionActions.connectDefault(m.id, true);
        if (!ok) {
          const last = connectionActions.lastConnectError[m.id];
          failed.push(`${m.name}: ${last?.message ?? "connect failed"}`);
        }
        continue;
      }
      // A stopped host is confirmed once, per host: it is the provider
      // saying the machine is off, and skipping that check because the
      // user is opening several at once would dial a box that cannot
      // answer. Declining skips just that one.
      if (m.status === "stopped") {
        const ok = await showConfirm({
          title: "Host is stopped",
          message: `${m.name} is stopped in the provider.\n\nConnect anyway?`,
          okLabel: "Connect",
        });
        if (!ok) continue;
      }
      if (!asked(m) && !(await askOpen(["dyn:" + m.entryId]))) continue;
      try {
        const out = await withTakeover(() => api.sshConnectDynamic(m.folderId, m.entryId));
        if (!out.ok && out.cancelled) continue;
        if (!out.ok) throw out.error;
        const res = out.value;
        sessions.add({
          sessionId: res.session_id,
          connectionId: "dyn:" + m.entryId,
          name: m.name,
          hostname: m.hostname,
          status: "connected",
        });
        paneTabs.addTab(res.session_id, m.name);
        opened = true;
      } catch (err: any) {
        failed.push(`${m.name}: ${err?.message ?? String(err)}`);
      }
    }
    // Switched once at the end rather than per host: the view flip also
    // hands the keyboard to the active pane, and doing that on every
    // iteration would move focus around while the rest are still dialling.
    if (opened) view.setTab("terminal");
    if (off.length === 1) toast.info(off[0].hint, 5000);
    else if (off.length > 1) toast.info(`Skipped ${off.length} disabled: ${off.map((o) => o.name).join(", ")}`, 6000);
    if (failed.length === 1) {
      toast.err(`Connect failed: ${failed[0]}`);
    } else if (failed.length > 1) {
      toast.err(`${failed.length} of ${set.length} failed to connect:\n${failed.join("\n")}`);
    }
  }

  function onKey(e: KeyboardEvent) {
    if (e.key === "Escape") {
      e.preventDefault();
      // With a query typed, Escape clears it so the next search can be
      // typed straight away - closing the palette there would throw away
      // any marked hosts, which is the opposite of what someone
      // collecting a set across several searches wants. A second Escape,
      // on an empty box, closes as before.
      if (query !== "") {
        query = "";
        activeIdx = 0;
        return;
      }
      onClose();
    } else if (e.key === "ArrowDown") {
      e.preventDefault();
      activeIdx = Math.min(results.length - 1, activeIdx + 1);
      scrollActiveIntoView();
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      activeIdx = Math.max(0, activeIdx - 1);
      scrollActiveIntoView();
    } else if (e.key === "Enter") {
      e.preventDefault();
      const r = results[activeIdx];
      if (!r) return;
      // Ctrl/Cmd+Enter marks without connecting, so a set can be built
      // from the keyboard alone. Space is not usable for this - the
      // query field owns it.
      if (e.ctrlKey || e.metaKey) {
        if (markableId(r)) {
          toggleMark(r);
          activeIdx = Math.min(results.length - 1, activeIdx + 1);
          scrollActiveIntoView();
        }
        return;
      }
      chooseResult(r);
    }
  }

  function scrollActiveIntoView() {
    if (!listEl) return;
    queueMicrotask(() => {
      const el = listEl?.querySelector<HTMLElement>(`[data-idx="${activeIdx}"]`);
      el?.scrollIntoView({ block: "nearest" });
    });
  }

  // Hold the keyboard for as long as the palette is open. Claimed on
  // mount rather than when the input is focused, because the gap between
  // the two is exactly where a terminal finishing its connect used to
  // win the race. Released when the palette unmounts.
  $effect(() => claimKeyboard());

  $effect(() => {
    // Focus the input on mount.
    if (inputEl) {
      inputEl.focus();
    }
  });

  /** customIcon returns the per-row icon a connection or folder was given in
   *  the tree (an uploaded image, or a built-in lucide name + colour), or
   *  null for every other row kind. The palette used to draw only the
   *  generic type icon, so a host the user had deliberately marked with a
   *  colour or a picture looked like every other host here. The entries
   *  already carry the whole row, so nothing extra is fetched. */
  function customIcon(e: Entry): { imageId?: string | null; name?: string | null; color?: string | null } | null {
    const row = e.kind === "connection" ? e.conn : e.kind === "folder" ? e.folder : null;
    if (!row) return null;
    if (!row.icon_image_id && !row.icon_name) return null;
    return { imageId: row.icon_image_id, name: row.icon_name, color: row.icon_color };
  }

  function iconFor(e: Entry): Component {
    if (e.kind === "open_tab") return IconTerminal;
    if (e.kind === "session") return e.row.persistent ? IconTerminal : IconPlay;
    if (e.kind === "folder") return IconFolder;
    if (e.kind === "forward") return IconTunnel;
    if (e.kind === "bookmark") return IconExternalLink;
    if (e.kind === "dynamic_entry") return dynamicEntryIcon(e.entryKind);
    if (e.kind === "action") return e.workspace ? IconWorkspace : IconAction;
    return IconHost;
  }

  function rowKey(e: Entry): string {
    switch (e.kind) {
      case "open_tab": return "tab:" + e.tabId;
      case "folder": return "folder:" + e.folder.id;
      case "connection": return "conn:" + e.conn.id;
      case "session": return "sess:" + e.row.id;
      case "dynamic_entry": return "dyn:" + e.entryId;
      case "forward": return "fwd:" + e.spec.id;
      case "bookmark": return "bm:" + e.spec.id + ":" + e.bookmark.url;
      case "action": return "act:" + e.action.id;
    }
  }

  // True when the entry already has a live connected session - used
  // to render the label in green so the palette doubles as a quick
  // status indicator. Folders, forwards and bookmarks don't have a
  // direct "is connected" notion and stay default-coloured.
  function isEntryConnected(e: Entry): boolean {
    return entrySessionCount(e) > 0;
  }

  function entrySessionCount(e: Entry): number {
    if (e.kind === "connection") {
      return sessions.tabs.filter(
        (t) => t.connectionId === e.conn.id && t.status === "connected",
      ).length;
    }
    if (e.kind === "session") {
      return sessions.tabs.filter(
        (t) => t.terminalSessionId === e.row.id && t.status === "connected",
      ).length;
    }
    if (e.kind === "dynamic_entry") {
      const dynId = "dyn:" + e.entryId;
      return sessions.tabs.filter(
        (t) => t.connectionId === dynId && t.status === "connected",
      ).length;
    }
    return 0;
  }

  // A disabled host (on its own or through its folder) is listed, greyed
  // out and marked, so a search still finds it; choosing it is refused
  // with the reason, like a double-click in the tree. A bookmark follows
  // its connection, and so does a forward that is not running.
  function entryOff(e: Entry): boolean {
    if (e.kind === "connection") return tree.isConnectionDisabled(e.conn.id);
    if (e.kind === "session") return tree.isConnectionDisabled(e.conn.id);
    if (e.kind === "dynamic_entry") return tree.isDynamicEntryDisabled(e.folderId, e.entryId);
    if (e.kind === "bookmark") return tree.isConnectionDisabled(e.spec.connection_id);
    // A running forward stays usable: Enter stops it.
    if (e.kind === "forward") return !e.running && tree.isConnectionDisabled(e.spec.connection_id);
    return false;
  }
</script>

<div
  class="overlay"
  role="dialog"
  aria-modal="true"
  onkeydown={(e) => { if (e.key === "Escape") onClose(); }}
  tabindex="-1"
>
  <!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
  <div
    class="modal"
    role="document"
    use:clickOutside={{ onOutside: onClose, enabled: !selecting }}
    onkeydown={(e) => {
      // Handle nav here so the input's own keystrokes don't bubble up
      // to the window listener (which would re-trigger the global
      // tab-cycle / Ctrl+K shortcuts in App.svelte). The window
      // listener is intentionally bypassed for this palette since
      // we have to swallow propagation to keep typed input from
      // reaching App-level shortcuts; that swallow also blocks the
      // <svelte:window onkeydown={onKey}> we used to rely on for
      // arrow / enter / escape.
      if (
        e.key === "ArrowDown" ||
        e.key === "ArrowUp" ||
        e.key === "Enter" ||
        e.key === "Escape"
      ) {
        onKey(e);
        e.stopPropagation();
      } else {
        // Plain text input / Ctrl+K toggle - still need to stop
        // propagation so the parent shortcuts don't fire while the
        // user is typing into the search box.
        e.stopPropagation();
      }
    }}
  >
    <input
      bind:this={inputEl}
      bind:value={query}
      placeholder="Search connections, sessions, folders, tunnels, bookmarks… (&gt; for commands)"
      spellcheck="false"
      autocomplete="off"
    />
    <div class="list" bind:this={listEl}>
      {#if results.length === 0}
        <div class="empty">No matches.</div>
      {/if}
      {#each results as r, i (rowKey(r.entry))}
        {@const labelMatched = r.matchAgainst === r.entry.label}
        {@const segs = labelMatched
          ? highlightSegments(r.entry.label, r.positions)
          : [{ text: r.entry.label, match: false }]}
        {@const isConn = r.entry.kind === "connection"}
        {@const Ic = iconFor(r.entry)}
        {@const sessCount = entrySessionCount(r.entry)}
        {@const custom = customIcon(r.entry)}
        {@const connected = sessCount > 0}
        {@const markId = markableId(r)}
        {@const marked = markId !== null && markedSet.has(markId)}
        {@const off = entryOff(r.entry)}
        <!-- Keys are handled once, by the modal's onkeydown, on the row at
             activeIdx (focusing a row sets it). A row-level Enter handler
             as well made one Enter connect twice: the focused row and, as
             the event bubbled, the row under the mouse. -->
        <!-- svelte-ignore a11y_click_events_have_key_events -->
        <div
          class="row"
          class:active={i === activeIdx}
          class:marked
          class:off
          data-idx={i}
          role="button"
          tabindex="0"
          onclick={(e) => {
            if ((e.ctrlKey || e.metaKey) && markableId(r)) {
              e.preventDefault();
              toggleMark(r);
              return;
            }
            chooseResult(r);
          }}
          onmousemove={() => (activeIdx = i)}
          onfocus={() => (activeIdx = i)}
        >
          <span
            class="icon"
            class:tunnel-on={r.entry.kind === "forward" && r.entry.running}
            class:connected
            class:custom
          >{#if custom}
              <Icon imageId={custom.imageId} iconName={custom.name} iconColor={custom.color} size={14}>
                <Ic size={14} />
              </Icon>
            {:else}
              <Ic size={14} />
            {/if}</span>
          <div class="meta">
            <div class="label" class:connected>
              {#each segs as s}
                {#if s.match}<mark>{s.text}</mark>{:else}<span>{s.text}</span>{/if}
              {/each}
              {#if r.entry.kind === "forward" && r.entry.running}
                <span class="pill pill-on">running</span>
              {:else if r.entry.kind === "open_tab"}
                {@const tabHidden = paneTabs.tabs.find((t) => t.tabId === (r.entry as { tabId: string }).tabId)?.hidden}
                <span class="pill pill-tab">
                  {tabHidden ? "hidden tab - show it" : "open tab - jump to it"}
                </span>
              {:else if connected}
                <span class="pill pill-on">connected{sessCount > 1 ? ` (${sessCount})` : ""}</span>
              {/if}
            </div>
            {#if isConn && r.entry.kind === "connection"}
              {@const host = r.entry.conn.hostname}
              {@const ctags = r.entry.conn.tags ?? []}
              {#if host || ctags.length > 0}
                <div class="sub">
                  {#if host}<span class="sub-host">{host}</span>{/if}
                  {#each ctags as t}
                    <span
                      class="sub-tag"
                      class:hit={query.trim() && t.toLowerCase().includes(query.trim().toLowerCase())}
                    >{t}</span>
                  {/each}
                </div>
              {/if}
            {:else if r.entry.kind === "session"}
              <div class="sub">
                <span class="sub-host">{r.entry.row.persistent ? "tmux session" : "launcher"}</span>
                {#if r.entry.row.command}<span class="sub-host">{r.entry.row.command}</span>{/if}
              </div>
            {:else if r.entry.kind === "dynamic_entry"}
              <div class="sub">
                <span class="sub-host">{r.entry.hostname}</span>
                {#if r.entry.status === "stopped"}<span class="dyn-stopped">stopped</span>{/if}
                {#each r.entry.tags as t}
                  <span
                    class="sub-tag"
                    class:hit={query.trim() && t.toLowerCase().includes(query.trim().toLowerCase())}
                  >{t}</span>
                {/each}
              </div>
            {:else if r.entry.kind === "bookmark"}
              {@const bmConn = tree.connections.find((c) => c.id === (r.entry as any).spec.connection_id)}
              {@const bmConnected = !!bmConn && sessions.tabs.some((t) => t.connectionId === bmConn.id && t.status === "connected")}
              <div class="sub">
                {#if bmConn}<span class="bm-conn" class:on={bmConnected}>{bmConn.name}</span> · {/if}{r.entry.bookmark.url}
              </div>
            {:else if r.entry.kind === "forward"}
              {@const fwdConn = tree.connections.find((c) => c.id === (r.entry as any).spec.connection_id)}
              {@const fwdConnected = !!fwdConn && sessions.tabs.some((t) => t.connectionId === fwdConn.id && t.status === "connected")}
              {#if fwdConn}
                <div class="sub"><span class="bm-conn" class:on={fwdConnected}>{fwdConn.name}</span></div>
              {/if}
            {/if}
          </div>
          {#if off && !marked}
            <span class="hint">disabled</span>
          {:else if marked}
            <span class="hint marked-hint">marked</span>
          {:else if markId !== null && marks.length > 0}
            <span class="hint">^↵ mark</span>
          {:else if isConn || r.entry.kind === "dynamic_entry"}
            <span class="hint">↵ connect</span>
          {:else if r.entry.kind === "forward" && r.entry.spec.disabled && !r.entry.running}
            <span class="hint">disabled</span>
          {:else if r.entry.kind === "forward"}
            <span class="hint">↵ {r.entry.running ? "stop" : "start"}</span>
          {:else if r.entry.kind === "bookmark"}
            <span class="hint">↵ open</span>
          {:else if r.entry.kind === "action"}
            <span class="hint">↵ {r.entry.action.hint ?? "run"}</span>
          {:else}
            <span class="hint">↵ open</span>
          {/if}
        </div>
      {/each}
    </div>
    {#if marks.length > 0}
      <!-- The marked hosts are usually not in the current result list any
           more - the point of marking is collecting them across several
           searches - so they are listed here, each removable on its own. -->
      <div class="marked-bar">
        {#each marks as m (m.id)}
          <button
            class="marked-chip"
            title="Remove {m.name} from the set"
            onclick={() => (marks = marks.filter((x) => x.id !== m.id))}
          >{m.name} <span class="chip-x">×</span></button>
        {/each}
      </div>
    {/if}
    <footer>
      <span><kbd>↑↓</kbd> navigate</span>
      {#if marks.length > 0}
        <span class="marked-count">
          <kbd>↵</kbd> connect {marks.length} marked{activeAdds ? " + this" : ""}
        </span>
        <button class="clear-marks" onclick={() => (marks = [])}>clear</button>
      {:else}
        <span><kbd>↵</kbd> select</span>
        <span><kbd>Ctrl</kbd>+<kbd>↵</kbd> mark</span>
      {/if}
      <span><kbd>&gt;</kbd> commands</span>
      <span><kbd>Esc</kbd> {query ? "clear" : "close"}</span>
    </footer>
  </div>
</div>

<style>
  .overlay {
    position: fixed; inset: 0;
    background: rgba(0, 0, 0, 0.55);
    display: flex; align-items: flex-start; justify-content: center;
    z-index: 300;
    padding-top: 12vh;
  }
  .modal {
    background: var(--base); color: var(--text);
    border: 1px solid var(--surface0); border-radius: var(--r-md);
    width: min(640px, 92vw);
    max-height: 70vh;
    display: flex; flex-direction: column;
    overflow: hidden;
    box-shadow: 0 20px 60px rgba(0,0,0,0.6);
  }
  input {
    background: var(--mantle); color: var(--text);
    border: 0;
    border-bottom: 1px solid var(--surface0);
    padding: 0.7rem 0.9rem;
    font: inherit;
    font-size: var(--fs-md);
    outline: none;
  }
  .list {
    flex: 1;
    overflow: auto;
    padding: 0.3rem 0;
  }
  .empty {
    color: var(--overlay0);
    padding: 0.8rem 0.9rem;
    font-size: var(--fs-sm);
  }
  .row {
    display: flex;
    align-items: center;
    gap: 0.5rem;
    padding: 0.4rem 0.8rem;
    cursor: pointer;
  }
  .row.active {
    background: var(--surface0);
  }
  /* A marked row stays legible when it is also the active one, so the
     stripe is a border rather than a background it would fight with. */
  .row.marked {
    box-shadow: inset 2px 0 0 var(--mauve);
  }
  .row.marked .label { color: var(--mauve-text); }
  /* Same look as a disabled row in the tree. */
  .row.off .icon, .row.off .meta { opacity: 0.45; }
  .row.off .label { font-style: italic; }
  .marked-hint { color: var(--mauve-text); }
  .icon {
    width: 1.4rem;
    text-align: center;
    font-size: var(--fs-md);
  }
  .meta {
    flex: 1;
    min-width: 0;
  }
  .label {
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
    font-size: var(--fs-md);
  }
  .label mark {
    background: transparent;
    color: var(--yellow-text);
    font-weight: 600;
  }
  .sub {
    color: var(--overlay0);
    font-size: var(--fs-xs);
    margin-top: 0.05rem;
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.3rem;
  }
  .sub-host { color: var(--overlay0); }
  .sub-tag {
    display: inline-block;
    padding: 0.02rem 0.35rem;
    border-radius: var(--r-sm);
    background: var(--surface0);
    color: var(--overlay1);
    font-size: var(--fs-xs);
    font-family: ui-sans-serif, system-ui, sans-serif;
  }
  .sub-tag.hit { background: var(--yellow); color: var(--on-yellow); font-weight: 600; }
  .dyn-stopped {
    color: var(--tint-text, var(--yellow-text));
    background: color-mix(in srgb, var(--yellow) 14%, transparent);
    padding: 0.02rem 0.3rem;
    border-radius: var(--r-sm);
    margin-left: 0.4rem;
    font-size: var(--fs-xs);
  }
  .icon.tunnel-on { color: var(--green); }
  .icon.connected { color: var(--green); }
  /* A row with its own icon keeps the colour the user picked; the green
     "connected" tint would otherwise silently override it. The label is
     still tinted, so the connected state stays visible. */
  .icon.custom { color: inherit; }
  .label.connected { color: var(--green-text); }
  .bm-conn { color: var(--blue-text); }
  .bm-conn.on { color: var(--green-text); }
  .pill {
    display: inline-block;
    margin-left: 0.4rem;
    padding: 0.02rem 0.3rem;
    border-radius: 999px;
    font-size: var(--fs-xs);
    font-weight: 700;
    letter-spacing: 0.04em;
    text-transform: uppercase;
    vertical-align: middle;
    position: relative;
    top: -1px;
  }
  /* Distinct from .pill-on: that one means "this host has a session up", this
     one means "Enter switches to it instead of connecting again". */
  .pill-tab {
    background: color-mix(in srgb, var(--blue) 20%, transparent);
    color: var(--tint-text, var(--blue-text));
  }
  .pill-on { color: var(--on-accent); background: var(--green); }
  .hint {
    color: var(--overlay0);
    font-size: var(--fs-xs);
  }
  .marked-count { color: var(--mauve-text); }
  .marked-bar {
    display: flex; flex-wrap: wrap; gap: 0.3rem;
    padding: 0.4rem 0.8rem;
    border-top: 1px solid var(--surface0);
    max-height: 5.5rem; overflow-y: auto;
    /* The modal is a fixed-height flex column, so every child defaults to
       flex-shrink: 1. The result list can give up space (flex: 1), but this
       bar cannot: squeezed, it collapsed to a few pixels and the chips were
       sliced off at the top while the footer still said "connect 3 marked".
       It sizes to its content, scrolling internally past max-height. */
    flex: 0 0 auto;
  }
  .marked-chip {
    background: var(--surface0); border: 1px solid var(--mauve);
    color: var(--text); border-radius: var(--r-sm);
    padding: 0.1rem 0.4rem; font: inherit; font-size: var(--fs-xs);
    cursor: pointer; display: inline-flex; align-items: center; gap: 0.3rem;
  }
  .marked-chip:hover { border-color: var(--red); }
  .chip-x { color: var(--overlay1); }
  .marked-chip:hover .chip-x { color: var(--red-text); }
  .clear-marks {
    background: transparent; border: 0; padding: 0;
    color: var(--overlay1); font: inherit; font-size: inherit;
    text-decoration: underline; cursor: pointer;
  }
  .clear-marks:hover { color: var(--text); }
  footer {
    display: flex;
    gap: 1rem;
    padding: 0.4rem 0.9rem;
    border-top: 1px solid var(--surface0);
    color: var(--overlay0);
    font-size: var(--fs-xs);
    /* Same reason as .marked-bar: the key hints are what tell you Enter
       connects the marked set, so they must not be the thing that shrinks. */
    flex: 0 0 auto;
  }
  kbd {
    background: var(--crust);
    border: 1px solid var(--surface0);
    border-radius: var(--r-sm);
    padding: 0.05rem 0.3rem;
    font-size: var(--fs-xs);
    color: var(--subtext0);
    font-family: ui-monospace, monospace;
    margin-right: 0.2rem;
  }
</style>
