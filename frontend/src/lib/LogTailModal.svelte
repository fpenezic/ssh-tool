<script lang="ts">
  // Live remote log follow (journalctl -f / tail -F) against the active
  // session's target host. Mirrors TcpdumpModal's lifecycle: the backend
  // stream is a goroutine keyed by session that survives this view unmounting,
  // so a detached window re-attaches to it via a ring snapshot + watermark.
  //
  // Simpler than tcpdump: no decode/insights, just lines with a client-side
  // grep/highlight filter. Auth uses the shared root/sudo probe (many logs
  // need root); the sudo password is auto-fed from the connection when saved.

  import { onMount, onDestroy } from "svelte";
  import { logtail } from "./logtailStore.svelte";
  import { errMsg } from "./connectErrors";
  import { api, type TcpdumpProbeResult, type ContainerInfo, type LogTailLine, type LogTailActiveInfo, type LogTailSnapshotResult } from "./api";
  import { EventsOn } from "./wailsRuntime";
  import { clickOutside } from "./clickOutside";
  import { copyText } from "./clipboard";
  import { IconCopy } from "./iconMap";
  import { parseLine, parseQuery, groupLines, suggestQuery, type ParsedLine, type QuerySuggestion } from "./logparse";

  interface LogTailStats {
    source: string;
    lines: number;
    running: boolean;
  }
  interface Props {
    sessionId: string;
    onClose: () => void;
    hidden?: boolean;
    onMinimize?: () => void;
    onStats?: (s: LogTailStats) => void;
    embedded?: boolean;
    onDetach?: () => void;
  }
  let { sessionId, onClose, hidden = false, onMinimize, onStats, embedded = false, onDetach }: Props = $props();

  // ---- start form ----
  type Kind = "journal" | "file" | "container" | "compose";
  let kind = $state<Kind>("journal");
  let unit = $state("");
  let path = $state("");
  let lines = $state(200);

  // Container sources (docker / podman). engine is auto-detected on mount; the
  // container/compose radios only appear when an engine is present.
  let engine = $state("");
  // How the host's container engine has to be reached. A user who is not in
  // the `docker` group is a common setup, and it used to look identical to
  // "no containers running": the listing swallowed the permission error and
  // the picker just came back empty.
  let containerNeedsSudo = $state(false);
  let containerDenied = $state(false);
  let containerDenyReason = $state("");
  let containers = $state<ContainerInfo[]>([]);
  let projects = $state<string[]>([]);
  let container = $state("");
  let project = $state("");
  let listErr = $state<string | null>(null);
  let loadingList = $state(false);

  let probe = $state<TcpdumpProbeResult | null>(null);
  let probeErr = $state<string | null>(null);
  let useSavedPassword = $state(true);
  // Password prompt (sudo). Shown while the backend says needs_password: the
  // login cannot read the log itself, and there is no saved password or sudo
  // refused it.
  let pwdPrompt = $state(false);
  let pwdMsg = $state("");
  let pwd = $state("");

  // ---- live state ----
  let running = $state(false);
  let tailId = $state<string | null>(null);
  // The kept lines, parsed as they come in. Raw: replaced, never changed.
  let parsed = $state.raw<ParsedLine[]>([]);
  let totalLines = $state(0);
  let startErr = $state<string | null>(null);
  // Client-side filter. A bare word still greps (case-insensitive substring),
  // but the box also understands a tiny query language - level>=warn,
  // status=500, -noise, "quoted phrase" (see logparse.parseQuery). The filter
  // never touches the backend stream: the full history stays in parsed so
  // clearing it restores everything.
  let filter = $state("");
  // View mode, like tcpdump's segment toggle. "parsed" colours by severity and
  // shows a level tag (and enables grouping); "raw" is the plain-text view -
  // exactly the bytes the host sent, no colours/tags/grouping - for copy-paste
  // fidelity or when a format guess is wrong. The filter query works in both.
  let viewMode = $state<"parsed" | "raw">("parsed");
  // "Group similar" collapses repeated lines (same message modulo variables)
  // into one row with a count - the noise killer. Parsed view only, off by
  // default.
  let grouped = $state(false);
  let showHelp = $state(false); // operators cheat-sheet popover
  // How many lines are kept and filtered (the backend ring's cap), and how
  // many of them are drawn at most.
  const KEEP_CAP = 5000;
  const RENDER_CAP = 2000;

  // Sequence number of the newest line held. The snapshot and the live
  // batches overlap; a line at or below it is one we have.
  let lastSeq = 0;
  // Batches that came before the snapshot did; null once it is in.
  let early: LogTailLine[] | null = null;

  let unsubLine: (() => void) | null = null;
  let unsubEvent: (() => void) | null = null;

  // Autoscroll that sticks to the bottom while following, but yields to the
  // user: if they scroll up to read history, new lines stop yanking them down
  // until they scroll back near the bottom. stuck tracks that intent.
  let linesEl: HTMLDivElement | undefined = $state();
  let stuck = $state(true);
  function onScroll() {
    if (!linesEl) return;
    const gap = linesEl.scrollHeight - linesEl.scrollTop - linesEl.clientHeight;
    stuck = gap < 40; // near enough to the bottom counts as "following"
  }

  const sourceLabel = $derived(
    kind === "journal" ? (unit || "journal")
    : kind === "file" ? (path || "file")
    : kind === "container" ? `${container || "container"} (${engine || "docker"})`
    : kind === "compose" ? `${project || "compose"} (compose)`
    : "log",
  );

  // Compile the filter query once per keystroke, then apply.
  const compiled = $derived(parseQuery(filter));
  const matched = $derived(parsed.filter(compiled));

  // The rendered rows: either grouped (collapsed with counts) or the flat tail,
  // capped so the DOM stays bounded on a long follow.
  const visibleRows = $derived.by(() => {
    if (viewMode === "parsed" && grouped) {
      const groups = groupLines(matched);
      return groups.length > RENDER_CAP ? groups.slice(groups.length - RENDER_CAP) : groups;
    }
    const flat = matched.map((l) => ({ line: l, count: 1, lastTs: l.ts }));
    return flat.length > RENDER_CAP ? flat.slice(flat.length - RENDER_CAP) : flat;
  });
  const countText = $derived.by(() => {
    const n = (x: number) => x.toLocaleString("en-US");
    const kept = totalLines > parsed.length ? `last ${n(parsed.length)} of ${n(totalLines)} lines` : parsed.length === 1 ? "1 line" : `${n(parsed.length)} lines`;
    const out = filter.trim() ? `${n(matched.length)} match in ${kept}` : kept;
    return visibleRows.length === RENDER_CAP ? `${out}, newest ${n(RENDER_CAP)} shown` : out;
  });

  $effect(() => {
    onStats?.({ source: sourceLabel, lines: totalLines, running });
  });

  // Stick to the bottom as new lines land, unless the user scrolled up.
  // Depend on totalLines (the cumulative backend counter, always growing) and
  // parsed - NOT visibleRows.length, which stays flat once the ring is at
  // its cap even as content changes, so the effect would never re-run. The
  // rAF waits out the DOM update so scrollHeight reflects the new lines.
  $effect(() => {
    void totalLines;
    void parsed;
    void filter;
    void grouped;
    void viewMode;
    if (!stuck || !linesEl) return;
    requestAnimationFrame(() => {
      if (linesEl && stuck) linesEl.scrollTop = linesEl.scrollHeight;
    });
  });

  onMount(async () => {
    // Opened from the Services tab on a unit: start on that unit's journal.
    const pre = logtail.takePreset(sessionId);
    if (pre?.unit) { kind = "journal"; unit = pre.unit; }
    try {
      probe = await api.tcpdumpProbe(sessionId);
    } catch (e: any) {
      probeErr = `Probe failed: ${e?.message ?? e}`;
    }
    // Detect a container engine so the container/compose sources can be offered.
    try {
      const cp = await api.containerEngineProbe(sessionId);
      if (cp.available) {
        engine = cp.engine;
        containerNeedsSudo = !!cp.needs_sudo;
        containerDenied = !!cp.denied;
        containerDenyReason = cp.reason ?? "";
      }
    } catch { /* no engine - container sources stay hidden */ }
    // Re-attach to a tail already running for this session (this window just
    // received it via a detach/open).
    try {
      const existing = await api.logtailActiveForSession(sessionId);
      if (existing.tail_id) await attach(existing);
    } catch { /* none - show the start form */ }
  });

  onDestroy(() => {
    cleanupSubs();
    // Deliberately does NOT stop the backend stream: an unmount is a detach.
  });

  function cleanupSubs() {
    unsubLine?.(); unsubLine = null;
    unsubEvent?.(); unsubEvent = null;
  }

  function addLines(incoming: LogTailLine[]) {
    const fresh = incoming.filter((l) => l.seq > lastSeq);
    if (!fresh.length) return;
    lastSeq = fresh[fresh.length - 1].seq;
    totalLines = lastSeq;
    const next = parsed.concat(fresh.map((l) => parseLine(l.text)));
    parsed = next.length > KEEP_CAP ? next.slice(next.length - KEEP_CAP) : next;
  }

  function onState(ev: string, msg: string) {
    if (ev === "needs_password") {
      pwdMsg = msg;
      pwdPrompt = true;
      running = true;
    } else if (ev === "started") {
      pwdPrompt = false;
      startErr = null;
      running = true;
    } else if (ev === "reconnecting") {
      // stream dropped, backend is retrying - keep running=true, note it.
      startErr = msg || "reconnecting...";
    } else if (ev === "failed") {
      backToForm(msg || "The log could not be read");
    } else if (ev === "ended") {
      running = false;
      pwdPrompt = false;
      if (msg) startErr = msg;
    }
  }

  // Follow a tail that is already running in the backend. Subscribe first,
  // then read what came before: the lines, and the state (sudo may have
  // asked for a password before this window could hear it).
  let followGen = 0; // Start and a re-attach can both follow; the later one counts
  async function follow(id: string) {
    const gen = ++followGen;
    cleanupSubs();
    tailId = id;
    parsed = [];
    totalLines = 0;
    lastSeq = 0;
    early = [];
    let heard = false;
    running = true;
    unsubLine = EventsOn(`logtail_line_batch:${id}`, (b: any) => {
      const incoming: LogTailLine[] = b?.lines ?? [];
      if (early) early.push(...incoming);
      else addLines(incoming);
    });
    unsubEvent = EventsOn(`logtail_event:${id}`, (e: any) => {
      heard = true;
      onState(e?.event ?? "", e?.msg ?? "");
    });
    let snap: LogTailSnapshotResult | null = null;
    try {
      snap = await api.logtailSnapshot(id);
    } catch { /* live lines only */ }
    if (tailId !== id || gen !== followGen) return;
    const waiting = early ?? [];
    early = null;
    addLines(snap?.lines ?? []);
    addLines(waiting);
    if (!heard && snap?.event) onState(snap.event, snap.msg);
  }

  // Ends the tail and shows the start form again.
  function backToForm(msg: string | null = null) {
    if (tailId) api.logtailStop(tailId).catch(() => {});
    cleanupSubs();
    tailId = null;
    running = false;
    pwdPrompt = false;
    pwd = "";
    parsed = [];
    startErr = msg;
  }

  async function attach(info: LogTailActiveInfo) {
    kind = (info.kind as Kind) || "journal";
    unit = info.unit || "";
    path = info.path || "";
    engine = info.engine || engine;
    container = info.container || "";
    project = info.project || "";
    await follow(info.tail_id);
  }

  // Load running containers for the picker (also called by a refresh button).
  async function loadContainers() {
    listErr = null;
    loadingList = true;
    try {
      containers = await api.containerList(sessionId, engine, containerNeedsSudo);
      if (!container && containers.length > 0) container = containers[0].name;
    } catch (e: any) {
      listErr = errMsg(e);
    } finally {
      loadingList = false;
    }
  }

  async function loadProjects() {
    listErr = null;
    loadingList = true;
    try {
      projects = await api.composeProjectList(sessionId, engine, containerNeedsSudo);
      if (!project && projects.length > 0) project = projects[0];
    } catch (e: any) {
      listErr = errMsg(e);
    } finally {
      loadingList = false;
    }
  }

  // Lazily load the right list when the user switches to a container source.
  $effect(() => {
    if (running || tailId) return;
    if (kind === "container" && engine && containers.length === 0) loadContainers();
    if (kind === "compose" && engine && projects.length === 0) loadProjects();
  });

  async function start() {
    startErr = null;
    if (kind === "file" && !path.trim()) { startErr = "File path required"; return; }
    if (kind === "container" && !container.trim()) { startErr = "Pick a container"; return; }
    if (kind === "compose" && !project.trim()) { startErr = "Pick a compose project"; return; }
    try {
      const id = await api.logtailStart({
        session_id: sessionId,
        kind,
        unit: unit.trim(),
        path: path.trim(),
        lines,
        engine,
        container: container.trim(),
        project: project.trim(),
        root_user: probe?.root_user ?? false,
        sudo_no_pwd: probe?.sudo_no_pwd ?? false,
        use_saved_password: useSavedPassword,
      });
      await follow(id);
    } catch (e: any) {
      startErr = errMsg(e);
    }
  }

  async function submitPassword() {
    if (!tailId || !pwd) return;
    const p = pwd;
    const id = tailId;
    pwd = "";
    pwdPrompt = false; // before the call: a refusal opens it again
    try {
      await api.logtailProvidePassword(id, p);
    } catch (e: any) {
      if (tailId === id && running) pwdPrompt = true;
      startErr = errMsg(e);
    }
  }

  function closeCapture() {
    if (tailId) api.logtailStop(tailId).catch(() => {});
    cleanupSubs();
    parsed = [];
    tailId = null;
    running = false;
    onClose();
  }

  function dismiss() {
    if (hidden) return;
    if (embedded) { onClose(); return; }
    if (onMinimize) onMinimize();
    else closeCapture();
  }

  async function copyAll() {
    try {
      // Copy the raw text of the visible rows (grouped rows copy their
      // representative line, prefixed with the count).
      const text = visibleRows
        .map((r) => (r.count > 1 ? `x${r.count}\t${r.line.raw}` : r.line.raw))
        .join("\n");
      await copyText(text, { label: "Lines" });
    } catch { /* ignore */ }
  }

  // ---- autocomplete ----
  let filterEl = $state<HTMLInputElement | undefined>();
  let suggestions = $state<QuerySuggestion[]>([]);
  let sugIndex = $state(0);

  function refreshSuggestions() {
    const el = filterEl;
    if (!el) { suggestions = []; return; }
    // Sample the tail of the parsed lines so field-value suggestions reflect
    // real data without scanning the whole ring on every keystroke.
    const sample = parsed.length > 300 ? parsed.slice(parsed.length - 300) : parsed;
    suggestions = suggestQuery(filter, el.selectionStart ?? filter.length, sample);
    sugIndex = 0;
  }

  function acceptSuggestion(s: QuerySuggestion) {
    filter = s.insert;
    suggestions = [];
    // Restore focus and put the caret at the end of the inserted token.
    queueMicrotask(() => {
      if (filterEl) {
        filterEl.focus();
        const pos = s.insert.length;
        filterEl.setSelectionRange(pos, pos);
      }
      refreshSuggestions();
    });
  }

  function onFilterKeydown(e: KeyboardEvent) {
    if (suggestions.length === 0) return;
    if (e.key === "ArrowDown") {
      e.preventDefault();
      sugIndex = (sugIndex + 1) % suggestions.length;
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      sugIndex = (sugIndex - 1 + suggestions.length) % suggestions.length;
    } else if (e.key === "Enter" || e.key === "Tab") {
      e.preventDefault();
      acceptSuggestion(suggestions[sugIndex]);
    } else if (e.key === "Escape") {
      suggestions = [];
    }
  }
</script>

<div class="overlay" class:hidden class:embedded role="dialog" aria-modal="true" tabindex="-1"
     onkeydown={(e) => { if (e.key === "Escape") dismiss(); }}>
  <!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
  <div class="modal" role="document"
       use:clickOutside={{ onOutside: dismiss, enabled: !embedded }}
       onkeydown={(e) => e.stopPropagation()}>
    <header>
      <strong>log tail</strong>
      <span class="auth-state">
        {#if probe?.root_user}<span class="ok">root</span>
        {:else if probe?.sudo_no_pwd}<span class="ok">sudo</span>
        {:else if probe}<span>sudo only if this login cannot read the log</span>{/if}
      </span>
      {#if onDetach}
        <button class="detach" onclick={onDetach} title="Open in a separate window - stream keeps running so you can watch it while you type">⧉</button>
      {/if}
      {#if onMinimize}
        <button class="minimize" onclick={onMinimize} title={running ? "Minimise - stream keeps running" : "Minimise"}>-</button>
      {/if}
      <button class="close" onclick={closeCapture} title={running ? "Stop and close" : "Close"}>✕</button>
    </header>

    {#if probeErr}<div class="err">{probeErr}</div>{/if}

    {#if !running && !tailId}
      <div class="startform">
        <div class="kind-row">
          <label><input type="radio" bind:group={kind} value="journal" /> journalctl</label>
          <label><input type="radio" bind:group={kind} value="file" /> tail file</label>
          {#if engine}
            <label><input type="radio" bind:group={kind} value="container" /> container</label>
            <label><input type="radio" bind:group={kind} value="compose" /> compose</label>
          {/if}
        </div>
        {#if kind === "journal"}
          <label class="fld">
            <span>Unit (blank = whole journal)</span>
            <input bind:value={unit} placeholder="nginx" spellcheck="false" />
          </label>
        {:else if kind === "file"}
          <label class="fld">
            <span>Path</span>
            <input bind:value={path} placeholder="/var/log/syslog" spellcheck="false" />
          </label>
        {:else if kind === "container"}
          <label class="fld">
            <span>Container ({engine})</span>
            <div class="pick-row">
              <select bind:value={container}>
                {#if containers.length === 0}<option value="">{loadingList ? "loading..." : "no running containers"}</option>{/if}
                {#each containers as c}
                  <option value={c.name}>{c.name}{c.image ? ` - ${c.image}` : ""}</option>
                {/each}
              </select>
              <button type="button" class="refresh" onclick={loadContainers} title="Refresh list" disabled={loadingList}>↻</button>
            </div>
          </label>
        {:else if kind === "compose"}
          <label class="fld">
            <span>Compose project ({engine})</span>
            <div class="pick-row">
              <select bind:value={project}>
                {#if projects.length === 0}<option value="">{loadingList ? "loading..." : "no compose projects"}</option>{/if}
                {#each projects as p}
                  <option value={p}>{p}</option>
                {/each}
              </select>
              <button type="button" class="refresh" onclick={loadProjects} title="Refresh list" disabled={loadingList}>↻</button>
            </div>
          </label>
        {/if}
        {#if (kind === "container" || kind === "compose") && containerDenied}
          <div class="err">
            {engine} is installed but this user cannot reach the daemon, and
            sudo did not help.
            {#if containerDenyReason}<br /><span class="reason">{containerDenyReason}</span>{/if}
            <br />Add the user to the <code>{engine}</code> group, or use a login that can.
          </div>
        {:else if (kind === "container" || kind === "compose") && containerNeedsSudo}
          <div class="note">
            This user is not in the <code>{engine}</code> group, so the listing
            and the log stream run under sudo.
          </div>
        {/if}
        {#if listErr}<div class="err">{listErr}</div>{/if}
        <label class="fld">
          <span>Seed lines</span>
          <input type="number" bind:value={lines} min="1" max="5000" />
        </label>
        {#if probe && !probe.root_user && !probe.sudo_no_pwd && probe.has_candidate_password}
          <label class="chk"><input type="checkbox" bind:checked={useSavedPassword} /> use the saved password if sudo is needed</label>
        {/if}
        {#if startErr}<div class="err">{startErr}</div>{/if}
        <button class="primary" onclick={start}>Start</button>
      </div>
    {:else}
      <div class="toolbar">
        <div class="view-toggle" role="group" aria-label="view mode">
          <button class:active={viewMode === "parsed"} onclick={() => (viewMode = "parsed")} title="Colour by severity, show level tags">Parsed</button>
          <button class:active={viewMode === "raw"} onclick={() => (viewMode = "raw")} title="Plain text, exactly as sent">Raw</button>
        </div>
        <div class="filter-wrap">
          <input
            class="filter"
            bind:this={filterEl}
            bind:value={filter}
            placeholder="filter - grep, or level>=warn status=500 -noise"
            spellcheck="false"
            autocomplete="off"
            oninput={refreshSuggestions}
            onkeydown={onFilterKeydown}
            onfocus={refreshSuggestions}
            onblur={() => setTimeout(() => (suggestions = []), 120)}
          />
          {#if suggestions.length > 0}
            <div class="suggest">
              {#each suggestions as s, i}
                <button
                  type="button"
                  class="sug"
                  class:active={i === sugIndex}
                  onmousedown={(e) => { e.preventDefault(); acceptSuggestion(s); }}
                >
                  <span class="sug-label">{s.label}</span>
                  {#if s.hint}<span class="sug-hint">{s.hint}</span>{/if}
                </button>
              {/each}
            </div>
          {/if}
        </div>
        {#if viewMode === "parsed"}
          <label class="chk" title="Collapse repeated lines into one row with a count">
            <input type="checkbox" bind:checked={grouped} /> group
          </label>
        {/if}
        <span class="count" title={totalLines > parsed.length ? "Older lines are gone from this window; the filter searches the ones kept." : undefined}>{countText}</span>
        <button class="tb help-btn" onclick={() => (showHelp = !showHelp)} title="Filter operators">?</button>
        <button class="tb" onclick={copyAll} title="Copy visible lines"><IconCopy size={13} /></button>
      </div>
      {#if showHelp}
        <div class="help" use:clickOutside={{ onOutside: () => (showHelp = false) }}>
          <div><code>word</code> substring (case-insensitive)</div>
          <div><code>"a phrase"</code> substring with spaces</div>
          <div><code>-word</code> / <code>!word</code> exclude</div>
          <div><code>level&gt;=warn</code> severity at least (error/warn/info/debug/trace)</div>
          <div><code>level=error</code> exact severity</div>
          <div><code>status=500</code> <code>method=POST</code> match a parsed field</div>
          <div class="help-note">Terms combine with AND. Tab / Enter accepts a suggestion.</div>
        </div>
      {/if}
      {#if startErr}<div class="notice">{startErr}</div>{/if}
      {#if pwdPrompt}
        <div class="pwd">
          <span>{pwdMsg ? `${pwdMsg}.` : "This login cannot read the log."} sudo password</span>
          <!-- svelte-ignore a11y_autofocus -->
          <input type="password" autofocus bind:value={pwd} onkeydown={(e) => { if (e.key === "Enter") submitPassword(); }} />
          <button onclick={submitPassword}>OK</button>
          <button onclick={() => backToForm()}>Cancel</button>
        </div>
      {/if}
      <div class="lines" class:raw={viewMode === "raw"} bind:this={linesEl} onscroll={onScroll}>
        {#each visibleRows as row}
          {#if viewMode === "raw"}
            <div class="ln">{row.line.raw}</div>
          {:else}
            <div class="ln level-{row.line.level}">
              {#if row.count > 1}<span class="grp-count">x{row.count}</span>{/if}
              {#if row.line.level !== "none"}<span class="lvl-tag">{row.line.level}</span>{/if}
              <span class="ln-text">{row.line.raw}</span>
            </div>
          {/if}
        {/each}
        {#if visibleRows.length === 0 && !pwdPrompt}
          <div class="empty">{filter.trim() ? "No lines match the filter." : "Waiting for log output..."}</div>
        {/if}
      </div>
    {/if}
  </div>
</div>

<style>
  .overlay {
    position: fixed; inset: 0;
    background: rgba(0, 0, 0, 0.55);
    display: flex; align-items: flex-start; justify-content: center;
    z-index: 320;
    padding-top: 6vh;
  }
  .overlay.hidden { display: none; }
  .overlay.embedded {
    position: static; background: none; padding: 0; z-index: auto; height: 100%;
    /* Full-height column so the modal (and its flex:1 lines area) get a
       bounded height to scroll within, instead of collapsing to content. */
    display: flex; flex-direction: column; align-items: stretch;
    justify-content: stretch; min-height: 0;
  }
  .modal {
    background: var(--base); color: var(--text);
    border: 1px solid var(--surface0); border-radius: var(--r-md);
    width: min(900px, 95vw); max-height: 85vh;
    display: flex; flex-direction: column; overflow: hidden;
    box-shadow: 0 20px 60px rgba(0,0,0,0.6);
  }
  .overlay.embedded .modal {
    width: 100%; max-width: none; max-height: none; height: 100%;
    flex: 1; min-height: 0;
    border: 0; border-radius: 0; box-shadow: none;
  }
  header {
    display: flex; align-items: center; gap: 0.8rem;
    padding: 0.55rem 0.9rem; background: var(--mantle);
    border-bottom: 1px solid var(--surface0); font-size: var(--fs-md);
  }
  .auth-state { flex: 1; font-size: var(--fs-sm); }
  .auth-state .ok { color: var(--green-text); }
  .detach, .minimize, .close {
    background: transparent; color: var(--subtext0); border: 0;
    cursor: pointer; font: inherit; padding: 0 0.4rem; line-height: 1;
  }
  .detach { font-size: var(--fs-md); }
  .minimize { font-size: var(--fs-lg); }
  .detach:hover, .minimize:hover { color: var(--text); }
  .close:hover { color: var(--red-text); }
  .startform {
    display: flex; flex-direction: column; gap: 0.6rem; padding: 0.9rem;
  }
  .kind-row { display: flex; flex-wrap: wrap; gap: 0.5rem 1rem; font-size: var(--fs-sm); }
  .fld { display: flex; flex-direction: column; gap: 0.2rem; font-size: var(--fs-sm); }
  .fld input, .fld select {
    background: var(--mantle); color: var(--text);
    border: 1px solid var(--surface0); border-radius: var(--r-sm); padding: 0.35rem 0.5rem;
  }
  .pick-row { display: flex; gap: 0.4rem; align-items: center; }
  .pick-row select { flex: 1; min-width: 0; }
  .refresh {
    background: var(--surface0); color: var(--text); border: 0; border-radius: var(--r-sm);
    padding: 0.35rem 0.6rem; cursor: pointer; font-size: var(--fs-md); line-height: 1;
  }
  .refresh:hover { background: var(--surface1); }
  .refresh:disabled { opacity: 0.5; cursor: default; }
  .chk { font-size: var(--fs-sm); display: flex; align-items: center; gap: 0.4rem; }
  .primary {
    align-self: flex-start; background: var(--primary); color: var(--crust);
    border: 0; border-radius: var(--r-sm); padding: 0.4rem 1rem; cursor: pointer;
  }
  .toolbar {
    display: flex; align-items: center; gap: 0.6rem;
    padding: 0.4rem 0.7rem; background: var(--crust);
    border-bottom: 1px solid var(--surface0);
  }
  .view-toggle {
    display: flex; gap: 1px; background: var(--mantle);
    border: 1px solid var(--surface0); border-radius: var(--r-sm); overflow: hidden;
  }
  .view-toggle button {
    background: transparent; color: var(--subtext0); border: 0;
    padding: 0.25rem 0.6rem; cursor: pointer; font: inherit; font-size: var(--fs-sm);
  }
  .view-toggle button:hover { background: var(--surface0); color: var(--text); }
  .view-toggle button.active { background: var(--surface0); color: var(--text); }
  .filter-wrap { position: relative; flex: 1; }
  .filter {
    width: 100%; box-sizing: border-box; background: var(--mantle); color: var(--text);
    border: 1px solid var(--surface0); border-radius: var(--r-sm); padding: 0.25rem 0.5rem;
    font-size: var(--fs-sm);
  }
  .suggest {
    position: absolute; top: calc(100% + 2px); left: 0; right: 0; z-index: 10;
    background: var(--mantle); border: 1px solid var(--surface1); border-radius: var(--r-sm);
    box-shadow: 0 4px 12px rgba(0,0,0,0.35); max-height: 40vh; overflow-y: auto;
  }
  .sug {
    display: flex; align-items: baseline; gap: 0.6rem; width: 100%;
    background: transparent; border: 0; text-align: left; cursor: pointer;
    padding: 0.28rem 0.55rem; color: var(--text); font-size: var(--fs-sm);
  }
  .sug.active, .sug:hover { background: var(--surface0); }
  .sug-label { font-family: var(--mono, ui-monospace, monospace); }
  .sug-hint { font-size: var(--fs-xs); color: var(--overlay1); }
  .chk { display: flex; align-items: center; gap: 0.25rem; font-size: var(--fs-xs); color: var(--subtext0); white-space: nowrap; cursor: pointer; }
  .help-btn { font-weight: 700; }
  .help {
    position: absolute; z-index: 12; margin: 0.2rem 0.7rem; padding: 0.5rem 0.7rem;
    background: var(--mantle); border: 1px solid var(--surface1); border-radius: var(--r-md);
    box-shadow: 0 4px 12px rgba(0,0,0,0.35); font-size: var(--fs-sm); line-height: 1.7;
  }
  .help code {
    background: var(--surface0); border-radius: var(--r-sm); padding: 0 0.25rem;
    font-family: var(--mono, ui-monospace, monospace);
  }
  .help-note { margin-top: 0.3rem; color: var(--overlay1); font-size: var(--fs-xs); }
  .count { font-size: var(--fs-xs); color: var(--overlay1); white-space: nowrap; }
  .tb {
    background: transparent; border: 0; color: var(--subtext0);
    cursor: pointer; padding: 0.1rem 0.3rem;
  }
  .tb:hover { color: var(--text); }
  .notice { padding: 0.3rem 0.7rem; font-size: var(--fs-xs); color: var(--yellow-text); }
  .pwd {
    display: flex; align-items: center; gap: 0.5rem;
    padding: 0.4rem 0.7rem; background: var(--mantle); font-size: var(--fs-sm);
  }
  .pwd input {
    flex: 1; background: var(--base); color: var(--text);
    border: 1px solid var(--surface0); border-radius: var(--r-sm); padding: 0.25rem 0.5rem;
  }
  .pwd button {
    background: var(--surface0); color: var(--text); border: 0;
    border-radius: var(--r-sm); padding: 0.25rem 0.7rem; cursor: pointer;
  }
  .lines {
    flex: 1; min-height: 0; overflow-y: auto; padding: 0.4rem 0.7rem;
    font-family: var(--mono, ui-monospace, monospace); font-size: var(--fs-sm);
    line-height: 1.4; background: var(--base);
  }
  .ln { white-space: pre-wrap; word-break: break-word; }
  /* Severity colours - tinted text, theme-aware. */
  .ln.level-error { color: var(--red-text); }
  .ln.level-warn { color: var(--yellow-text); }
  .ln.level-info { color: var(--text); }
  .ln.level-debug { color: var(--overlay1); }
  .ln.level-trace { color: var(--overlay0); }
  .ln.level-none { color: var(--subtext1); }
  .lvl-tag {
    display: inline-block; min-width: 3.4em; margin-right: 0.5rem;
    font-size: var(--fs-xs); text-transform: uppercase; letter-spacing: 0.03em;
    opacity: 0.75; vertical-align: baseline;
  }
  .grp-count {
    display: inline-block; margin-right: 0.4rem; padding: 0 0.3rem;
    background: var(--surface1); color: var(--subtext0); border-radius: var(--r-sm);
    font-size: var(--fs-xs); font-weight: 600;
  }
  .empty { color: var(--overlay0); padding: 1rem 0; text-align: center; }
  .err { color: var(--red-text); padding: 0.3rem 0.7rem; font-size: var(--fs-sm); }
  /* The daemon's own refusal text, quoted verbatim under our explanation. */
  .reason { color: var(--subtext0); font-family: var(--font-mono, monospace); font-size: var(--fs-sm); }
  /* Not a failure - the tail will work, it just needs elevation. */
  .note { color: var(--yellow-text); padding: 0.3rem 0.7rem; font-size: var(--fs-sm); line-height: 1.4; }
  .note code, .err code {
    background: var(--surface0); border-radius: var(--r-sm);
    padding: 0 0.2rem; font-size: 0.95em;
  }
</style>
