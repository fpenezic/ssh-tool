<script lang="ts">
  // History of what an LLM (MCP bridge) did: run / type / connect / read, with
  // the command, gate (auto / approved / denied), exit status and, collapsible,
  // the LLM's explanation and the risks the approval prompt showed, plus (for
  // runs) the captured output. Opened per-pane (filtered to one session)
  // or globally from the status bar (all sessions). Live via the mcp_activity
  // event; seeded from McpActivityList.
  import { onMount, onDestroy } from "svelte";
  import { api, type McpActivity } from "./api";
  import { EventsOn } from "./wailsRuntime";
  import { showHidden } from "./hiddenText";
  import { clickOutside } from "./clickOutside";
  import { IconAlertTriangle, IconChevronRight, IconKey } from "./iconMap";

  interface Props {
    // Empty = all sessions (global panel); otherwise filter to this session.
    sessionId?: string;
    // "down" opens below the anchor (toolbar); "up" opens above (status bar).
    placement?: "down" | "up";
    onClose: () => void;
  }
  let { sessionId = "", placement = "down", onClose }: Props = $props();

  // Oldest first, newest at the bottom - reads like a terminal. The IPC
  // returns newest-first, so reverse on load; live events append.
  let items = $state<McpActivity[]>([]);
  let kindFilter = $state<"" | McpActivity["kind"]>("");
  let search = $state("");
  let expanded = $state<Set<number>>(new Set());
  let unsub: (() => void) | null = null;
  let listEl = $state<HTMLElement | null>(null);

  function scrollToBottom() {
    // Wait a tick so the new row is in the DOM before measuring.
    requestAnimationFrame(() => { if (listEl) listEl.scrollTop = listEl.scrollHeight; });
  }

  async function load() {
    try {
      const rows = (await api.mcpActivityList(sessionId)) ?? [];
      items = rows.reverse(); // newest-first -> oldest-first
      scrollToBottom();
    } catch { /* ignore */ }
  }

  onMount(() => {
    load();
    unsub = EventsOn("mcp_activity", (e: any) => {
      const a = e as McpActivity;
      if (sessionId && a.session_id !== sessionId) return;
      if (items.some((x) => x.seq === a.seq)) return;
      // Append (newest at the bottom), cap to the backend ring size.
      items = [...items, a].slice(-500);
      scrollToBottom();
    });
  });
  onDestroy(() => { if (unsub) unsub(); });

  const filtered = $derived(
    items.filter((a) => {
      if (kindFilter && a.kind !== kindFilter) return false;
      if (search) {
        const q = search.toLowerCase();
        const hay = [a.command, a.session, a.explanation ?? ""].join("\n").toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    }),
  );

  function toggle(seq: number) {
    const next = new Set(expanded);
    if (next.has(seq)) next.delete(seq); else next.add(seq);
    expanded = next;
  }

  function fmtTime(ts: number): string {
    return new Date(ts * 1000).toLocaleTimeString(undefined, { hour12: false });
  }

  // A row opens when it has anything below the line: output, the LLM's
  // explanation or the risks ssh-tool listed.
  function hasDetail(a: McpActivity): boolean {
    return !!a.output || !!a.explanation || (a.risks?.length ?? 0) > 0;
  }

  function gateClass(gate: string): string {
    if (gate === "denied") return "denied";
    if (gate === "approved") return "approved";
    return "auto";
  }
</script>

<div class="pop" class:up={placement === "up"} use:clickOutside={{ onOutside: onClose }}>
  <header>
    <span class="title">LLM activity{sessionId ? " (this session)" : ""}</span>
    <button class="close" title="Close" onclick={onClose}>×</button>
  </header>

  <div class="controls">
    <input class="search" placeholder="Filter…" bind:value={search} />
    <select bind:value={kindFilter}>
      <option value="">all</option>
      <option value="run">run</option>
      <option value="type">type</option>
      <option value="connect">connect</option>
      <option value="read">read</option>
      <option value="file">file</option>
      <option value="db">db</option>
      <option value="kafka">kafka</option>
      <option value="facts">facts</option>
    </select>
  </div>

  {#if filtered.length === 0}
    <div class="empty">No LLM activity{search || kindFilter ? " matches the filter" : " yet"}.</div>
  {:else}
    <ul class="list" bind:this={listEl}>
      {#each filtered as a (a.seq)}
        <li class="row">
          <button
            class="line"
            class:has-output={hasDetail(a)}
            onclick={() => hasDetail(a) && toggle(a.seq)}
            title={hasDetail(a) ? "Show details" : ""}
          >
            <span class="ts">{fmtTime(a.ts)}</span>
            {#if hasDetail(a)}
              <span class="chev" class:open={expanded.has(a.seq)}><IconChevronRight size={11} /></span>
            {:else}
              <span class="chev-spacer"></span>
            {/if}
            <span class="kind {a.kind}">{a.kind}</span>
            {#if !sessionId}<span class="sess">{a.session}</span>{/if}
            <span class="cmd">{showHidden(a.command)}</span>
            {#if a.risks?.length}<span class="risk-mark" title="ssh-tool saw risks in this command"><IconAlertTriangle size={11} /></span>{/if}
            {#if a.sudo_password}<span class="sudo-mark" title="Your saved password was given to sudo for this command"><IconKey size={11} /></span>{/if}
            {#if a.exit === "error"}<span class="exit err">err</span>
            {:else if a.exit === "ok"}<span class="exit ok">ok</span>{/if}
            <span class="gate {gateClass(a.gate)}">{a.gate}</span>
          </button>
          {#if expanded.has(a.seq)}
            {#if a.explanation}
              <div class="expl">
                <div class="expl-label">What the LLM said it does <span class="unverified">not verified</span></div>
                <p class="expl-text">{a.explanation}</p>
              </div>
            {/if}
            {#if a.risks?.length}
              <div class="risks">
                <div class="risks-label"><IconAlertTriangle size={11} /> ssh-tool saw in the command:</div>
                <ul>{#each a.risks as r (r)}<li>{r}</li>{/each}</ul>
              </div>
            {/if}
            {#if a.output}<pre class="output">{a.output}</pre>{/if}
          {/if}
        </li>
      {/each}
    </ul>
  {/if}
</div>

<style>
  /* Shared visual shell for both placements. */
  .pop {
    z-index: 200;
    width: min(560px, 96vw);
    max-height: 65vh;
    display: flex;
    flex-direction: column;
    background: var(--base);
    border: 1px solid var(--surface0);
    border-radius: var(--r-md);
    box-shadow: 0 8px 24px rgba(0,0,0,0.45);
    font-size: var(--fs-sm);
  }
  /* Toolbar (pane): drop below the anchor, aligned to its right edge. */
  .pop:not(.up) {
    position: absolute;
    top: calc(100% + 4px);
    right: 0;
  }
  /* Status bar (global): open above the button, aligned to its left edge
     (the status-bar robot sits on the left, so a left-anchored panel opens
     into the window instead of off the right side). */
  .pop.up {
    position: absolute;
    left: 0;
    bottom: calc(100% + 4px);
  }
  header {
    display: flex; align-items: center; justify-content: space-between;
    padding: 0.45rem 0.6rem; border-bottom: 1px solid var(--surface0);
  }
  .title { font-weight: 600; color: var(--text); }
  .close {
    background: transparent; border: 0; color: var(--overlay0);
    font-size: var(--fs-lg); line-height: 1; cursor: pointer; padding: 0 0.2rem;
  }
  .close:hover { color: var(--text); }
  .controls { display: flex; gap: 0.4rem; padding: 0.4rem 0.6rem; }
  .search {
    flex: 1; background: var(--mantle); border: 1px solid var(--surface1);
    border-radius: var(--r-sm); color: var(--text); padding: 0.25rem 0.4rem; font: inherit; font-size: var(--fs-sm);
  }
  .controls select {
    background: var(--mantle); border: 1px solid var(--surface1);
    border-radius: var(--r-sm); color: var(--text); font: inherit; font-size: var(--fs-sm);
  }
  .empty { padding: 1rem 0.6rem; color: var(--overlay0); text-align: center; }
  .list { list-style: none; margin: 0; padding: 0.2rem; overflow-y: auto; }
  .row { border-radius: var(--r-sm); }
  .line {
    display: flex; align-items: center; gap: 0.4rem; width: 100%;
    background: transparent; border: 0; color: var(--text);
    padding: 0.28rem 0.4rem; cursor: default; font: inherit; text-align: left;
  }
  .line.has-output { cursor: pointer; }
  .line.has-output:hover { background: var(--surface0); }
  .ts { color: var(--overlay0); font-variant-numeric: tabular-nums; flex-shrink: 0; }
  .chev { color: var(--overlay0); display: inline-flex; transition: transform 0.1s; flex-shrink: 0; }
  .chev.open { transform: rotate(90deg); }
  .chev-spacer { width: 11px; flex-shrink: 0; }
  .kind {
    flex-shrink: 0; padding: 0.05rem 0.4rem; border-radius: var(--r-sm);
    font-size: var(--fs-xs); font-weight: 600; text-transform: uppercase;
    background: var(--surface1); color: var(--subtext0);
  }
  .kind.run { background: var(--blue); color: var(--base); }
  .kind.type { background: var(--mauve); color: var(--base); }
  .kind.connect { background: var(--green); color: var(--base); }
  .kind.read { background: var(--surface1); color: var(--subtext0); }
  .kind.file { background: var(--yellow); color: var(--on-yellow); }
  .sess { color: var(--overlay1); flex-shrink: 0; max-width: 8rem; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .cmd {
    flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
    font-family: ui-monospace, monospace; font-size: var(--fs-sm);
  }
  .exit { flex-shrink: 0; font-size: var(--fs-xs); padding: 0 0.25rem; border-radius: var(--r-sm); }
  .exit.ok { color: var(--green-text); }
  .exit.err { color: var(--red-text); }
  .gate {
    flex-shrink: 0; font-size: var(--fs-xs); padding: 0.05rem 0.35rem; border-radius: 999px;
  }
  .gate.auto { background: var(--surface1); color: var(--overlay1); }
  .gate.approved { background: var(--green); color: var(--base); }
  .gate.denied { background: var(--red); color: var(--base); }
  .gate.yolo { background: var(--peach); color: var(--base); }
  .risk-mark { flex-shrink: 0; color: var(--peach-text); display: inline-flex; }
  .sudo-mark { color: var(--yellow-text); display: inline-flex; }
  .expl, .risks { margin: 0 0.4rem 0.35rem 2rem; font-size: var(--fs-sm); }
  .expl-label { color: var(--overlay1); font-size: var(--fs-xs); font-weight: 600; }
  .unverified { font-weight: 400; margin-left: 0.3rem; }
  .expl-text { margin: 0.15rem 0 0; color: var(--subtext1); white-space: pre-wrap; overflow-wrap: anywhere; }
  .risks-label { color: var(--peach-text); font-weight: 600; font-size: var(--fs-xs); display: flex; align-items: center; gap: 0.3rem; }
  .risks ul { margin: 0.15rem 0 0; padding-left: 1.1rem; color: var(--subtext1); }
  .output {
    margin: 0 0.4rem 0.4rem 2rem; padding: 0.45rem 0.55rem;
    background: var(--crust); border: 1px solid var(--surface1); border-radius: var(--r-sm);
    font-family: ui-monospace, monospace; font-size: var(--fs-sm); color: var(--subtext1);
    white-space: pre-wrap; word-break: break-all; max-height: 30vh; overflow-y: auto;
  }
</style>
