<script lang="ts">
  // What the detail pane shows when nothing is selected: recent
  // connections, workspaces, network profiles and a line of state (vault,
  // sync, backup, update, issues). Everything here is data the app already
  // keeps; nothing is fetched from a remote. The recents get the liveness
  // dot by registering with probeState like an expanded folder does, so a
  // host is probed only while it is on screen and only when probing is on.
  import { onMount } from "svelte";
  import { tree, sessions, selection, view } from "./stores.svelte";
  import { api, type Connection, type NetworkProfileInfo } from "./api";
  import { connectionActions, withTakeover } from "./connectionActions.svelte";
  import { probeState } from "./probeState.svelte";
  import { workspaces } from "./workspaces.svelte";
  import { networkProfiles, vpnSilent, vpnState } from "./networkProfiles.svelte";
  import { askVpnStop } from "./vpnStop";
  import { profileKindTitle, profileRunsHere, NOT_ON_MOBILE_TITLE } from "./networkKind";
  import { issues } from "./issues.svelte";
  import { updateCheck } from "./updateCheck.svelte";
  import { vaultState } from "./vaultState.svelte";
  import { syncState } from "./syncState.svelte";
  import { quickConnect } from "./quickConnect.svelte";
  import { toast } from "./toast.svelte.ts";
  import { errMsg } from "./connectErrors";
  import { isMobile } from "./platform";
  import UpdateModal from "./UpdateModal.svelte";
  import { resolveNow, savedCommands } from "./savedCommands.svelte";
  import { fleet, folderHostIds, fleetHostName, PICKED, TLS_WARN_DAYS, type FactsSnapshot, type ReportSettings } from "./fleetStore.svelte";
  import { hostIssues } from "./factsIssues";
  import { failedIgnore } from "./failedIgnore.svelte";
  import { EventsOn } from "./wailsRuntime";
  import Icon from "./Icon.svelte";
  import {
    IconHistory, IconHost, IconWorkspace, IconVpn, IconLock, IconRefresh,
    IconSave, IconDownload, IconAlertTriangle, IconGlobe, IconTerminal, IconActivity, IconAction,
  } from "./iconMap";

  const RECENT_COUNT = 9;

  const recent = $derived(tree.recent(RECENT_COUNT));
  const liveIds = $derived(new Set(
    sessions.tabs.filter((t) => t.status === "connected").map((t) => t.connectionId),
  ));

  probeState.loadEnabled();
  $effect(() => {
    const ids = recent.map((c) => c.id);
    for (const id of ids) probeState.register(id);
    return () => { for (const id of ids) probeState.unregister(id); };
  });

  function ago(sec: number | null): string {
    if (!sec) return "";
    const d = Math.max(0, Date.now() / 1000 - sec);
    if (d < 60) return "now";
    if (d < 3600) return `${Math.floor(d / 60)} min`;
    if (d < 86400) return `${Math.floor(d / 3600)} h`;
    if (d < 2 * 86400) return "yesterday";
    return `${Math.floor(d / 86400)} days`;
  }

  function where(c: Connection): string {
    const parts: string[] = [];
    let f = tree.folderById(c.folder_id ?? null);
    for (let guard = 0; f && guard < 64; guard++) {
      parts.unshift(f.name);
      f = tree.folderById(f.parent_id ?? null);
    }
    return [parts.join(" / "), c.hostname].filter(Boolean).join(" - ");
  }

  function connect(c: Connection) {
    void connectionActions.connectDefault(c.id);
  }

  // ---- workspaces ----
  // The sync passphrase lives in the vault: read before an auto-unlock
  // finishes, sync looks unconfigured. Read the state once the vault status
  // is known and unlocked, and again each time the Connections view comes
  // back (the pane stays mounted while Settings is open, where sync and
  // backup are changed) and after a push or pull.
  $effect(() => {
    if (!vaultState.loading && vaultState.status === "unlocked" && view.tab === "connections") void loadState();
  });
  onMount(() => {
    const offs = [
      EventsOn("sync_auto_pushed", () => { void loadState(); }),
      // A pull replaces the stored facts runs and report settings too.
      EventsOn("profile_reloaded", () => {
        void loadState();
        reportSettings = {};
        void loadFacts();
        void loadHidden();
      }),
    ];
    return () => offs.forEach((off) => off());
  });
  onMount(() => {
    if (!workspaces.list.length) void workspaces.load();
    void networkProfiles.load();
  });
  const wsList = $derived(
    [...workspaces.list].sort((a, b) => (b.last_opened_at ?? 0) - (a.last_opened_at ?? 0)).slice(0, 6),
  );
  function tabCount(layoutJSON: string): number {
    try { return (JSON.parse(layoutJSON)?.tabs ?? []).length; } catch { return 0; }
  }
  function openWorkspace(id: string) {
    workspaces.open(id).catch((e) => toast.err(errMsg(e)));
  }

  // ---- network profiles ----
  let npBusy = $state<Record<string, boolean>>({});
  function npLine(np: NetworkProfileInfo): string {
    const how = np.on_demand === "ask" ? "asks first" : np.on_demand === "manual" ? "connects by hand" : "";
    return [profileKindTitle(np), np.mode === "auto" ? "direct first" : "", how, vpnState(np).text].filter(Boolean).join(" - ");
  }
  async function npToggle(np: NetworkProfileInfo) {
    npBusy = { ...npBusy, [np.id]: true };
    try {
      if (np.status.running) {
        if (await askVpnStop(np)) await api.networkProfileStop(np.id);
      }
      else {
        const out = await withTakeover(() => api.networkProfileTest(np.id));
        if (!out.ok && out.cancelled) return;
        if (!out.ok) throw out.error;
        if (!out.value.running) toast.err(`Tunnel ${np.name} did not start`);
        else if (vpnSilent(np.kind, out.value)) toast.err(`${np.name} started, but the VPN server has not answered yet`);
      }
      await networkProfiles.load(true);
    } catch (e) {
      toast.err(errMsg(e));
    } finally {
      const n = { ...npBusy };
      delete n[np.id];
      npBusy = n;
    }
  }

  // ---- state line ----
  let syncOn = $state(false);
  let syncAuto = $state(false);
  let lastSync = $state(0);
  let backupOn = $state(false);
  let lastBackup = $state(0);
  const backupStale = $derived(backupOn && Date.now() / 1000 - lastBackup > 3 * 86400);
  async function loadState() {
    try {
      const cfg = await api.syncConfigGet();
      syncOn = !!cfg && cfg.has_passphrase && !!(cfg.url || cfg.sftp_host || cfg.has_dropbox_token
        || cfg.has_onedrive_token || cfg.has_gdrive_token);
      syncAuto = !!cfg?.auto;
      lastSync = cfg?.last_sync_at ?? 0;
    } catch { syncOn = false; }
    try {
      backupOn = !!(await api.autoBackupPrefsGet())?.enabled;
      const list = (await api.backupsList()) ?? [];
      lastBackup = list.reduce((m, b) => Math.max(m, Date.parse(b.created_at) / 1000 || 0), 0);
    } catch { /* no backups yet */ }
  }
  function when(sec: number): string {
    if (!sec) return "never";
    const d = new Date(sec * 1000);
    const today = new Date().toDateString() === d.toDateString();
    return today
      ? `today ${d.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" })}`
      : d.toLocaleDateString(undefined, { month: "short", day: "numeric" });
  }
  let updateOpen = $state(false);

  // ---- fleet ----
  // The latest stored facts run per folder, judged by that folder's report
  // settings: the same rules as the health report. Nothing runs on the
  // hosts; the age of each run is shown.
  let factsRuns = $state<Record<string, FactsSnapshot>>({});
  let reportSettings = $state<Record<string, ReportSettings>>({});
  let factsLoaded = $state(false);
  // A save, a profile pull and the first load can overlap; only the newest
  // answer is kept.
  let factsSeq = 0;
  async function loadFacts() {
    const seq = ++factsSeq;
    try {
      const runs = ((await api.factsLatest()) ?? {}) as Record<string, FactsSnapshot>;
      if (seq !== factsSeq) return;
      factsRuns = runs;
      for (const id of Object.keys(runs)) {
        // Not filtered by folder here: the tree may still be loading.
        if (reportSettings[id]) continue;
        // Straight from Go, not fleet's cache, which a pull leaves stale.
        api.factsReportSettingsGet(id)
          .then((rs) => { if (seq === factsSeq) reportSettings = { ...reportSettings, [id]: rs }; })
          .catch(() => {});
      }
    } catch { /* no facts gathered yet */ }
    factsLoaded = true;
  }
  onMount(() => {
    void loadFacts();
    void loadHidden();
    void fleet.init();
    return EventsOn("fleet_facts_saved", () => { void loadFacts(); });
  });
  interface FleetRow { folderId: string; label: string; at: number; hosts: number; bad: number; noAnswer: number; red: boolean; lines: string[] }
  const fleetRows = $derived.by(() => {
    const out: FleetRow[] = [];
    for (const [folderId, snap] of Object.entries(factsRuns)) {
      const folder = tree.folderById(folderId);
      const rs = reportSettings[folderId];
      if ((!folder && folderId !== PICKED) || !rs) continue;
      const ok = snap.results.filter((r) => r.state === "ok");
      const lines: string[] = [];
      let bad = 0, red = false;
      for (const r of ok) {
        const is = hostIssues(r, snap, rs, (h, u) => (rs.expectedUnits ?? []).includes(u) || failedIgnore.isIgnored(h.connection_id, u));
        if (!is.length) continue;
        bad++;
        if (is.some((i) => i.level === "red")) red = true;
        lines.push(`${r.name}: ${is.map((i) => i.text).join(", ")}`);
      }
      const noAnswer = snap.results.length - ok.length;
      out.push({ folderId, label: folderId === PICKED ? pickedLabel(snap) : where2(folderId), at: snap.at, hosts: snap.results.length, bad, noAnswer, red: red || noAnswer > 0, lines });
    }
    return out.sort((a, b) => Number(b.red) - Number(a.red) || b.bad - a.bad || a.label.localeCompare(b.label));
  });
  const certRows = $derived.by(() => {
    void fleet.tls;
    return Object.keys(fleet.tls)
      .map((id) => ({ id, d: fleet.daysLeft(id) }))
      .filter((x): x is { id: string; d: number } => x.d !== null && x.d < TLS_WARN_DAYS)
      .sort((a, b) => a.d - b.d);
  });
  function where2(folderId: string): string {
    const parts: string[] = [];
    let f = tree.folderById(folderId);
    for (let guard = 0; f && guard < 64; guard++) {
      parts.unshift(f.name);
      f = tree.folderById(f.parent_id ?? null);
    }
    return parts.join(" / ");
  }
  // The servers picked for the last run without a folder.
  function pickedLabel(snap: FactsSnapshot): string {
    const names = snap.results.map((r) => r.name);
    return names.length <= 3 ? names.join(", ") : `${names.slice(0, 2).join(", ")} and ${names.length - 2} more`;
  }
  function openReport(row: FleetRow) {
    if (row.folderId === PICKED) {
      const run = factsRuns[PICKED];
      resolveNow(run.picked ?? run.results.map((r) => ({ connection_id: r.connection_id, name: r.name })))
        .catch((e) => { toast.err(errMsg(e)); return { ids: [] as string[] }; }) // the report itself is stored
        .then((r) => {
          if ("missing" in r && r.missing.length) toast.info(`No longer here: ${r.missing.join(", ")}`, 6000);
          fleet.show({ tool: "facts", ids: r.ids, label: row.label, showSnapshot: true });
        });
      return;
    }
    fleet.show({ tool: "facts", ids: folderHostIds(row.folderId), label: tree.folderById(row.folderId)?.name ?? row.label, folderId: row.folderId, showSnapshot: true });
  }
  // Folders hidden from the list: folder id -> time of the run hidden. A
  // newer run brings the folder back. In the settings table, so it follows
  // the profile like the runs themselves.
  const HIDDEN_KEY = "home_fleet_hidden";
  let fleetHidden = $state<Record<string, number>>({});
  let showHidden = $state(false);
  async function loadHidden() {
    try {
      const v = JSON.parse((await api.settingsGet(HIDDEN_KEY)) || "{}");
      fleetHidden = v && typeof v === "object" && !Array.isArray(v) ? v : {};
    } catch {
      fleetHidden = {};
    }
  }
  const isHidden = (row: FleetRow) => (fleetHidden[row.folderId] ?? 0) >= row.at;
  async function setHidden(row: FleetRow, on: boolean) {
    const before = fleetHidden;
    // Marks of runs that are gone or replaced are dropped on the way.
    const next = Object.fromEntries(Object.entries(before).filter(([id, at]) => id !== row.folderId && factsRuns[id]?.at <= at));
    if (on) next[row.folderId] = row.at;
    fleetHidden = next;
    try {
      await api.settingsSet(HIDDEN_KEY, JSON.stringify(next));
    } catch (e) {
      fleetHidden = before;
      toast.err(errMsg(e));
    }
  }
  const fleetVisible = $derived(fleetRows.filter((r) => !isHidden(r)));
  const fleetHiddenRows = $derived(fleetRows.filter(isHidden));
  const FLEET_COUNT = 8;
  let fleetAll = $state(false);
  const fleetShown = $derived([
    ...(fleetAll ? fleetVisible : fleetVisible.slice(0, FLEET_COUNT)),
    ...(showHidden ? fleetHiddenRows : []),
  ]);
  function factsAge(ms: number): string {
    const a = ago(Math.floor(ms / 1000));
    return a === "now" ? "just now" : a === "yesterday" ? "yesterday" : `${a} ago`;
  }

  let qcText = $state("");
  function quick(e: SubmitEvent) {
    e.preventDefault();
    quickConnect.show(qcText.trim());
    qcText = "";
  }
</script>

<div class="home">
  <div class="state">
    {#if vaultState.locked}
      <button class="chip warn" onclick={() => window.dispatchEvent(new CustomEvent("vault-unlock-now"))}
        title="Stored passwords, keys and tokens cannot be read until the vault is unlocked">
        <IconLock size={13} /> Vault locked - unlock
      </button>
    {:else if !vaultState.loading && vaultState.status === "not_initialized"}
      <button class="chip warn" onclick={() => window.dispatchEvent(new CustomEvent("vault-unlock-now"))}
        title="Passwords, keys and catalog sign-ins need a vault to be saved">
        <IconLock size={13} /> No vault yet - create one
      </button>
    {:else if !vaultState.loading}
      <span class="chip"><IconLock size={13} class="ok" /> Vault unlocked</span>
    {/if}
    {#if syncState.remoteAhead}
      <button class="chip warn" onclick={() => syncState.quickPull()} title="Pull the newer profile">
        <IconRefresh size={13} /> Sync: newer profile{syncState.remoteAhead.device ? ` from ${syncState.remoteAhead.device}` : ""} - pull
      </button>
    {:else if syncOn}
      <button class="chip" onclick={() => view.setTabSettingsSection("sync")}>
        <IconRefresh size={13} class="ok" /> Sync{syncAuto ? " (auto)" : ""} <span class="dim">- {when(lastSync)}</span>
      </button>
    {/if}
    {#if backupOn}
      <button class="chip" class:warn={backupStale} onclick={() => view.setTabSettingsSection("backup")}
        title={backupStale ? "Auto backup is on, but the newest backup is older than 3 days" : ""}>
        <IconSave size={13} class={backupStale ? "" : "ok"} /> Backup <span class="dim">- {when(lastBackup)}</span>
      </button>
    {:else}
      <button class="chip" onclick={() => view.setTabSettingsSection("backup")} title="Turn on a daily encrypted backup in Settings">
        <IconSave size={13} /> Auto backup off{#if lastBackup}<span class="dim">&nbsp;- last {when(lastBackup)}</span>{/if}
      </button>
    {/if}
    {#if updateCheck.available}
      <button class="chip link" onclick={() => (updateOpen = true)}>
        <IconDownload size={13} /> Update {updateCheck.latest} available
      </button>
    {/if}
  </div>

  {#if issues.items.length}
    <ul class="issues">
      {#each issues.items as it (it.id)}
        <li class:error={it.severity === "error"}>
          <IconAlertTriangle size={14} />
          <span class="it-title" title={it.detail}>{it.title}</span>
          <button class="btn small" onclick={it.action}>{it.actionLabel}</button>
          {#if it.dismiss}
            <button class="btn small" title={it.dismissHint} onclick={it.dismiss}>Dismiss</button>
          {/if}
        </li>
      {/each}
    </ul>
  {/if}

  <form class="qc" onsubmit={quick}>
    <label for="home-qc">Quick connect</label>
    <input id="home-qc" bind:value={qcText} placeholder="user@host:port" autocomplete="off" spellcheck="false" />
    <button type="submit" class="btn primary">Connect</button>
  </form>

  <div class="grid">
    <section class="card">
      <header>
        <IconHistory size={14} />
        <h2>Recent</h2>
      </header>
      {#if recent.length === 0}
        <p class="none">Connections you open show up here.</p>
      {/if}
      {#each recent as c (c.id)}
        {@const live = liveIds.has(c.id)}
        {@const probe = live ? null : probeState.stateOf(c.id)}
        {@const stage = connectionActions.connectStage[c.id]}
        {@const offHint = tree.sessionDisabledHint(c.id, c.name)}
        <div class="row" class:disabled={!!offHint}>
          <span class="ico" title={live ? "Connected" : probe === "up" ? "Reachable" : probe === "down" ? "Unreachable" : ""}>
            <Icon imageId={c.icon_image_id} iconName={c.icon_name} iconColor={c.icon_color} size={16}>
              {#if c.protocol === "web"}<IconGlobe size={16} />{:else if c.protocol === "local"}<IconTerminal size={16} />{:else}<IconHost size={16} />{/if}
            </Icon>
            {#if live || probe === "up" || probe === "down"}
              <span class="badge" class:live class:up={probe === "up"} class:down={probe === "down"}></span>
            {/if}
          </span>
          <button class="name" onclick={() => selection.selectConnection(c.id)} ondblclick={() => connect(c)} title={offHint ?? "Click to edit, double-click to connect"}>
            <span class="nm">{c.name}</span>
            <span class="sub">{where(c)}</span>
          </button>
          <span class="ago">{ago(tree.lastUsed(c))}</span>
          <button class="btn small" onclick={() => connect(c)} disabled={stage !== undefined || !!offHint} title={offHint ?? stage ?? ""}>
            {offHint ? "Disabled" : stage === undefined ? "Connect" : stage === "Queued" ? "Queued" : "Connecting..."}
          </button>
        </div>
      {/each}
    </section>

    <div class="side">
      <section class="card">
        <header>
          <IconWorkspace size={14} />
          <h2>Workspaces</h2>
        </header>
        {#if wsList.length === 0}
          <p class="none">Save open tabs as a workspace from the Workspaces menu in the status bar.</p>
        {:else}
          <div class="ws">
            {#each wsList as w (w.id)}
              {@const n = tabCount(w.layout_json)}
              <button class="ws-card" onclick={() => openWorkspace(w.id)} title="Open the workspace's tabs">
                <span class="nm">{w.name}</span>
                <span class="sub">{n === 1 ? "1 tab" : `${n} tabs`}{workspaces.isOpen(w.id) ? " - open" : ""}</span>
              </button>
            {/each}
          </div>
        {/if}
      </section>

      {#if savedCommands.list.length}
        <section class="card">
          <header>
            <IconAction size={14} />
            <h2>Saved commands</h2>
          </header>
          {#each savedCommands.list as s (s.id)}
            <div class="row">
              <button class="name" onclick={() => savedCommands.open(s, false)} title={`${s.body}\n\nClick to look at it first, Run to run it at once`}>
                <span class="nm">{s.name}</span>
                <span class="sub">{savedCommands.where(s)}</span>
              </button>
              <button class="btn small" onclick={() => savedCommands.open(s, true)} title="Run it now">Run</button>
            </div>
          {/each}
        </section>
      {/if}

      <section class="card">
          <header>
            <IconVpn size={14} />
            <h2>Network profiles</h2>
          </header>
          {#if !networkProfiles.list.length && !networkProfiles.loading}
            <p class="none">No network profiles yet. <button class="link" onclick={() => view.setTabSettingsSection("network")}>Add one in Settings</button></p>
          {/if}
          {#each networkProfiles.list as np (np.id)}
            {@const here = !isMobile || profileRunsHere(np)}
            <div class="row">
              <span class="pill" class:up={vpnState(np).tone === "ok"} class:silent={vpnSilent(np.kind, np.status)} title={vpnState(np).title}></span>
              <button class="name" onclick={() => view.openNetworkProfile(np.id)} title="Open in Settings">
                <span class="nm">{np.name}</span>
                <span class="sub">{npLine(np)}</span>
              </button>
              <button class="btn small" onclick={() => npToggle(np)}
                disabled={npBusy[np.id] || !here || (np.paused && !np.status.running)}
                title={!here ? NOT_ON_MOBILE_TITLE : np.paused ? "Paused: resume the profile in Settings" : ""}>
                {npBusy[np.id] ? "..." : np.status.running ? "Disconnect" : "Connect"}
              </button>
            </div>
          {/each}
        </section>
    </div>
  </div>

  <section class="card">
      <header>
        <IconActivity size={14} />
        <h2>Fleet</h2>
        <span class="hint">from the last facts run per folder, and the last one on picked servers; no new checks</span>
      </header>
      {#if factsLoaded && !fleetRows.length && !certRows.length}
        <p class="none">No facts gathered yet. Select a folder or some servers and click Gather facts; they show up here.</p>
      {/if}
      {#each fleetShown as row (row.folderId)}
        {@const hidden = isHidden(row)}
        <div class="frow" class:hidden>
          <span class="nm f-folder" title={row.label}>{row.label}</span>
          {#if row.bad || row.noAnswer}
            <span class="problems f-state" class:red={row.red}>
              {[row.bad && `${row.bad} of ${row.hosts} need attention`, row.noAnswer && `${row.noAnswer} did not answer`].filter(Boolean).join(", ")}
            </span>
            <span class="sub f-issue" title={row.lines.join("\n")}>{row.lines[0] ?? ""}{row.lines.length > 1 ? ` (+${row.lines.length - 1} more)` : ""}</span>
          {:else}
            <span class="sub ok-text f-state">all {row.hosts} OK</span>
            <span class="f-issue"></span>
          {/if}
          <span class="sub f-age">{factsAge(row.at)}</span>
          <span class="f-acts">
            <button class="btn small" onclick={() => openReport(row)}>Report</button>
            <button class="btn small" onclick={() => setHidden(row, !hidden)}
              title={hidden ? "Show this in the list again" : "Hide this until the next facts run; the report itself stays"}
            >{hidden ? "Unhide" : "Hide"}</button>
          </span>
        </div>
      {/each}
      {#if fleetVisible.length > FLEET_COUNT}
        <button class="more" onclick={() => (fleetAll = !fleetAll)}>
          {fleetAll ? "Show fewer" : `Show all ${fleetVisible.length} folders`}
        </button>
      {/if}
      {#if fleetHiddenRows.length}
        <button class="more" onclick={() => (showHidden = !showHidden)}>
          {showHidden ? "Do not show hidden folders" : `Show ${fleetHiddenRows.length} hidden ${fleetHiddenRows.length === 1 ? "folder" : "folders"}`}
        </button>
      {/if}
      {#if certRows.length}
        <div class="frow">
          <span class="nm f-folder">TLS certificates</span>
          <span class="problems f-certs">{certRows.map((c) => `${fleetHostName(c.id, fleet.tls[c.id]?.name)} ${c.d < 0 ? "expired" : `${c.d} days`}`).join(", ")}</span>
        </div>
      {/if}
    </section>

  <p class="keys">Ctrl+K search - Ctrl+Shift+T reopen closed tab - Ctrl+Shift+P snippets - Ctrl+1..9 switch tab</p>
</div>

{#if updateOpen}
  <UpdateModal onClose={() => (updateOpen = false)} />
{/if}

<style>
  .home { display: flex; flex-direction: column; gap: 1rem; max-width: 1800px; padding-top: 1rem; }
  .state { display: flex; flex-wrap: wrap; gap: 0.4rem; }
  .chip {
    display: inline-flex; align-items: center; gap: 0.35rem;
    padding: 0.25rem 0.6rem; border-radius: var(--r-md);
    background: var(--mantle); border: 1px solid var(--surface0);
    color: var(--text); font: inherit; font-size: var(--fs-sm);
  }
  button.chip { cursor: pointer; }
  button.chip:hover { border-color: var(--surface2); }
  .chip.link { color: var(--blue-text); }
  .chip.warn { color: var(--peach-text); border-color: var(--peach); }
  .chip :global(.ok) { color: var(--green-text); }
  .dim { color: var(--subtext0); }
  .issues { list-style: none; margin: 0; padding: 0; display: flex; flex-direction: column; gap: 0.3rem; }
  .issues li {
    display: flex; align-items: center; gap: 0.5rem;
    padding: 0.35rem 0.6rem; border-radius: var(--r-md);
    border: 1px solid var(--yellow); color: var(--text);
  }
  .issues li :global(svg) { color: var(--yellow); flex-shrink: 0; }
  .issues li.error { border-color: var(--red); }
  .issues li.error :global(svg) { color: var(--red); }
  .it-title { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .qc { display: flex; align-items: center; gap: 0.5rem; }
  .qc label, .card h2 {
    font-size: var(--fs-sm); text-transform: uppercase; letter-spacing: 0.05em;
    color: var(--subtext0); font-weight: 700; margin: 0;
  }
  .qc label { width: 7.5rem; flex-shrink: 0; }
  .qc input {
    flex: 1; min-width: 0;
    background: var(--mantle); color: var(--text);
    border: 1px solid var(--surface0); border-radius: var(--r-sm);
    padding: 0.35rem 0.5rem; font: inherit;
  }
  .qc input:focus { outline: 1px solid var(--blue); border-color: var(--blue); }
  .btn {
    background: var(--surface0); color: var(--text);
    border: 1px solid transparent; border-radius: var(--r-sm);
    padding: 0.4rem 0.85rem; font: inherit; line-height: 1.2; cursor: pointer;
  }
  .btn:hover:not(:disabled) { background: var(--surface1); }
  .btn:disabled { opacity: 0.5; cursor: not-allowed; }
  .btn.primary { background: var(--primary); color: var(--on-accent); font-weight: 600; }
  .btn.primary:hover:not(:disabled) { background: var(--primary-hover); }
  .hint { margin-left: auto; font-size: var(--fs-sm); color: var(--overlay1); }
  .problems { color: var(--peach-text); font-size: var(--fs-sm); max-width: 100%; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .problems.red { color: var(--red-text); }
  .ok-text { color: var(--green-text); }
  .grid { display: grid; grid-template-columns: minmax(0, 1.4fr) minmax(0, 1fr); gap: 1rem; align-items: start; }
  @media (max-width: 1000px) { .grid { grid-template-columns: minmax(0, 1fr); } }
  /* Fleet: one line per folder, columns lined up across rows. */
  .frow {
    display: grid; grid-template-columns: minmax(10rem, 1.2fr) minmax(12rem, 1fr) minmax(0, 2.5fr) 6rem auto;
    align-items: center; gap: 0.8rem;
    padding: 0.35rem 0.8rem; border-bottom: 1px solid var(--base);
  }
  .frow:last-child { border-bottom: 0; }
  .f-folder, .f-state, .f-issue { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .f-age { text-align: right; }
  .f-acts { display: inline-flex; gap: 0.4rem; }
  .frow.hidden > :not(.f-acts) { opacity: 0.55; }
  .f-certs { grid-column: 2 / -1; }
  @media (max-width: 1000px) {
    .frow { grid-template-columns: minmax(0, 1fr) auto; }
    .f-state, .f-issue, .f-age { grid-column: 1; }
    .f-acts { grid-column: 2; grid-row: 1; }
  }
  .more {
    width: 100%; background: none; border: 0; padding: 0.45rem; font: inherit; font-size: var(--fs-sm);
    color: var(--blue-text); cursor: pointer; border-top: 1px solid var(--base);
  }
  .more:hover { text-decoration: underline; }
  .side { display: flex; flex-direction: column; gap: 1rem; min-width: 0; }
  .card { border: 1px solid var(--surface0); border-radius: var(--r-md); background: var(--mantle); min-width: 0; }
  .card header {
    display: flex; align-items: center; gap: 0.45rem;
    padding: 0.55rem 0.8rem; border-bottom: 1px solid var(--surface0);
    color: var(--subtext0);
  }
  .none { color: var(--overlay1); margin: 0; padding: 0.7rem 0.8rem; font-size: var(--fs-md); }
  .row {
    display: flex; align-items: center; gap: 0.55rem;
    padding: 0.35rem 0.8rem; border-bottom: 1px solid var(--base);
    color: var(--overlay1);
  }
  .row:last-child { border-bottom: 0; }
  /* A disabled recent: greyed out like in the tree, Connect off. */
  .row.disabled .ico, .row.disabled .name { opacity: 0.45; }
  .row.disabled .nm { font-style: italic; }
  .ico { position: relative; display: inline-flex; flex-shrink: 0; color: var(--overlay1); }
  /* Liveness on the icon's corner: a row with no probe (a local shell, a
     folder that opts out, probing off) just shows its icon. */
  .badge {
    position: absolute; right: -3px; bottom: -2px;
    width: 7px; height: 7px; border-radius: 50%;
    border: 1.5px solid var(--mantle); background: var(--overlay0);
  }
  .badge.live { background: var(--blue); }
  .badge.up { background: var(--green); }
  .badge.down { background: var(--red); }
  .pill { width: 8px; height: 8px; border-radius: 50%; background: var(--overlay0); flex-shrink: 0; }
  .pill.up { background: var(--green); }
  .pill.silent { background: var(--yellow); }
  .name {
    flex: 1; min-width: 0; display: flex; flex-direction: column; align-items: flex-start;
    background: none; border: 0; padding: 0; font: inherit; text-align: left; cursor: pointer; color: var(--text);
  }
  .nm { font-weight: 600; }
  .sub { color: var(--subtext0); font-size: var(--fs-sm); max-width: 100%; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .name:hover .nm { color: var(--blue-text); }
  .ago { color: var(--subtext0); font-size: var(--fs-sm); width: 5rem; text-align: right; flex-shrink: 0; }
  .btn.small { font-size: var(--fs-sm); padding: 0.2rem 0.65rem; flex-shrink: 0; }
  .ws { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 0.5rem; padding: 0.7rem 0.8rem; }
  .ws-card {
    display: flex; flex-direction: column; align-items: flex-start; gap: 0.1rem;
    padding: 0.5rem 0.65rem; border-radius: var(--r-md); border: 1px solid var(--surface0);
    background: var(--base); color: var(--text); font: inherit; text-align: left; cursor: pointer; min-width: 0;
  }
  .ws-card:hover { border-color: var(--blue); }
  .ws-card .sub { font-size: var(--fs-sm); }
  .link { background: none; border: 0; padding: 0; font: inherit; color: var(--blue-text); cursor: pointer; }
  .link:hover { text-decoration: underline; }
  .keys { color: var(--overlay1); font-size: var(--fs-sm); margin: 0; }
</style>
