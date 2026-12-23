<script lang="ts">
  // Session rows under their connection. Behaves like a
  // connection row: click selects, double-click or Enter opens, right-click
  // for the menu. Sessions found on the server without a row follow, dimmed.
  import { untrack } from "svelte";
  import { treeSessions, ownerName, selectOwner, type SessionRowState } from "./treeSessions.svelte";
  import { collapsedSessions } from "./treeState.svelte";
  import { treeBookmarks } from "./treeBookmarks.svelte";
  import { dbTabs } from "./dbState.svelte";
  import { selection, sessions, tree, view } from "./stores.svelte";
  import { contextMenu } from "./contextMenu.svelte.ts";
  import Icon from "./Icon.svelte";
  import { IconTerminal, IconPlay, IconPencil, IconStop, IconX, IconRefresh, IconPlus } from "./iconMap";
  import type { TerminalSession } from "./api";

  let { connId, depth }: { connId: string; depth: number } = $props();
  const all = $derived(treeSessions.of(connId));
  const folded = $derived(collapsedSessions.isExpanded(connId));
  const rows = $derived(folded ? [] : all);
  const persistent = $derived(all.some((r) => r.persistent));
  const extra = $derived(folded || !persistent ? [] : treeSessions.extraOf(connId));
  const offHint = $derived(tree.sessionDisabledHint(connId, ownerName(connId)));

  // Ask the server again when a session of this connection comes, goes or
  // changes state. Only for connections that list persistent sessions.
  const live = $derived(
    sessions.tabs.filter((t) => t.connectionId === connId).map((t) => `${t.sessionId}:${t.status}`).join(),
  );
  $effect(() => {
    void live;
    const listed = persistent;
    untrack(() => { if (listed) treeSessions.scheduleStatus(connId); });
  });

  function ago(sec?: number): string {
    if (!sec) return "";
    const s = Math.max(0, Math.floor(Date.now() / 1000) - sec);
    if (s < 90) return "active just now";
    if (s < 5400) return `last active ${Math.round(s / 60)} min ago`;
    if (s < 129600) return `last active ${Math.round(s / 3600)} h ago`;
    return `last active ${Math.round(s / 86400)} days ago`;
  }
  function hint(state: SessionRowState, activity?: number): string {
    switch (state) {
      case "here": return "Open in this app";
      case "attached": return "Open in another place - opening it here takes it over";
      case "running": return `Running on the server${activity ? `, ${ago(activity)}` : ""}`;
      case "absent": return "Not running - opening it starts it";
      default: return "Connect to see whether it is running";
    }
  }

  function launcherHint(r: TerminalSession): string {
    return [
      r.become_user ? `As ${r.become_user}` : r.become_user === "" ? "No user switch" : "",
      r.start_dir ? `In ${r.start_dir}` : "",
      r.command ? `Runs: ${r.command.split("\n").join("; ")}` : "",
    ].filter(Boolean).join("\n");
  }
  function rowTitle(r: TerminalSession): string {
    const what = [
      r.persistent ? hint(treeSessions.stateOf(r).state, treeSessions.stateOf(r).activity) : "",
      launcherHint(r),
    ].filter(Boolean).join("\n");
    const open = r.persistent ? "Double-click to open" : "Double-click opens a new tab";
    return [r.name, ...(offHint ? [offHint] : [what, open])].filter(Boolean).join("\n");
  }

  // Double-click by timing, like connection rows: native dblclick does not
  // fire reliably on touch WebViews.
  let lastId = "";
  let lastAt = 0;
  async function select(r: TerminalSession): Promise<boolean> {
    if (treeSessions.selected?.id !== r.id && !(await treeSessions.release())) return false;
    if (!(await selectOwner(connId))) return false;
    if (!(await view.forceEditorTab(null))) return false;
    treeBookmarks.selected = null;
    dbTabs.treeSelected = null;
    treeSessions.selected = { id: r.id, connId };
    return true;
  }
  async function onClick(r: TerminalSession) {
    const now = Date.now();
    if (!(await select(r))) {
      lastId = "";
      return;
    }
    if (r.id === lastId && now - lastAt < 400) {
      lastId = "";
      void treeSessions.open(r);
    } else {
      lastId = r.id;
      lastAt = now;
    }
  }
  async function openMenu(e: MouseEvent, r: TerminalSession) {
    // Before the await, so the browser's own menu does not come up on Stay.
    e.preventDefault();
    if (!(await select(r))) return;
    contextMenu.show(e, [
      ...(offHint ? [] : [{ label: "Open", iconComponent: IconPlay, onSelect: () => void treeSessions.open(r) }]),
      { label: "Rename…", iconComponent: IconPencil, onSelect: () => void treeSessions.rename(r) },
      ...(offHint || !r.persistent ? [] : [{ label: "End session…", iconComponent: IconStop, onSelect: () => void treeSessions.end(connId, r.name, r.id) }]),
      { label: "Remove from tree…", iconComponent: IconX, onSelect: () => void treeSessions.remove(r) },
      ...(r.persistent ? [{ label: "Refresh status", iconComponent: IconRefresh, onSelect: () => void treeSessions.refreshStatus(connId) }] : []),
    ]);
  }
  function extraMenu(e: MouseEvent, name: string) {
    e.preventDefault();
    e.stopPropagation();
    contextMenu.show(e, [
      { label: "Add to tree", iconComponent: IconPlus, onSelect: () => void treeSessions.adopt(connId, name) },
      { label: "End session…", iconComponent: IconStop, onSelect: () => void treeSessions.end(connId, name) },
    ]);
  }
</script>

{#each rows as r (r.id)}
  {@const st = treeSessions.stateOf(r)}
  <div
    class="row {r.persistent ? st.state : 'launcher'}"
    class:selected={treeSessions.selectedRow(connId)?.id === r.id}
    class:disabled={!!offHint}
    style="--depth: {depth};"
    role="treeitem"
    tabindex="0"
    aria-selected={treeSessions.selectedRow(connId)?.id === r.id}
    data-kind="session"
    data-session-id={r.id}
    onfocus={() => { if (treeSessions.selectedRow(connId)?.id !== r.id) void select(r); }}
    title={rowTitle(r)}
    onclick={() => onClick(r)}
    oncontextmenu={(e) => openMenu(e, r)}
    onkeydown={(e) => {
      if (e.key === "Enter") {
        e.preventDefault();
        // Through the selection: Stay in an unsaved prompt opens nothing.
        void select(r).then((ok) => { if (ok) void treeSessions.open(r); });
      }
    }}
  >
    <span class="chev"></span>
    {#if r.icon_name || r.icon_image_id}
      <!-- Own icon in front; the type as a small mark after the name. -->
      <span class="icon"><Icon imageId={r.icon_image_id || null} iconName={r.icon_name} iconColor={r.icon_color} size={12} /></span>
      <span class="name">{r.name}</span>
      <span class="kind" aria-label={r.persistent ? "persistent session" : "launcher"}>{#if r.persistent}<IconTerminal size={10} />{:else}<IconPlay size={10} />{/if}</span>
    {:else}
      <span class="icon">{#if r.persistent}<IconTerminal size={12} />{:else}<IconPlay size={12} />{/if}</span>
      <span class="name">{r.name}</span>
    {/if}
    {#if r.persistent}<span class="dot" aria-label={hint(st.state)}></span>{/if}
  </div>
{/each}
{#each extra as name (name)}
  <div
    class="row extra"
    style="--depth: {depth};"
    role="treeitem"
    tabindex="0"
    aria-selected="false"
    data-kind="session-extra"
    title={`${name}\nRunning on the server, not in the tree. Right-click to add it.`}
    onclick={(e) => extraMenu(e, name)}
    oncontextmenu={(e) => extraMenu(e, name)}
    onkeydown={(e) => { if (e.key === "Enter") { e.preventDefault(); void treeSessions.adopt(connId, name); } }}
  >
    <span class="chev"></span>
    <span class="icon"><IconTerminal size={12} /></span>
    <span class="name">{name}</span>
    <span class="note">on server</span>
  </div>
{/each}

<style>
  .row {
    display: flex;
    align-items: center;
    gap: 0.25rem;
    width: 100%;
    padding: var(--row-pad-y) 0.4rem var(--row-pad-y) calc(0.4rem + var(--depth, 0) * 1rem);
    cursor: pointer;
    border-radius: var(--r-sm);
  }
  .row:hover { background: var(--surface0); }
  .row.selected { background: var(--surface1); }
  .row:focus-visible { outline: 1px solid var(--blue); outline-offset: -1px; }
  /* Same look as a disabled connection row (TreeNode). */
  .row.disabled { opacity: 0.45; }
  .row.disabled .name { font-style: italic; }
  .row.extra { opacity: 0.6; }
  .chev { width: 1rem; flex-shrink: 0; }
  .icon { width: 1.2rem; display: inline-flex; justify-content: center; flex-shrink: 0; color: var(--blue); }
  .kind { display: inline-flex; flex-shrink: 0; margin: 0 0.35rem 0 0.3rem; color: var(--overlay1); }
  .name {
    flex: 1; min-width: 3rem; overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
    color: var(--subtext1); font-size: 0.92em;
  }
  .row.here .name { font-weight: 600; color: var(--green-text); }
  .row.here .icon { color: var(--green); }
  .dot { width: 0.45rem; height: 0.45rem; border-radius: 50%; flex-shrink: 0; margin-right: 0.2rem; }
  .row.here .dot { background: var(--green); }
  .row.attached .dot { border: 1.5px solid var(--yellow); }
  .row.running .dot { background: var(--subtext1); }
  .row.absent .dot { border: 1.5px solid var(--overlay0); }
  .note { color: var(--overlay1); font-size: var(--fs-xs); flex-shrink: 0; }
  @media (pointer: coarse) {
    .row { padding-top: 0.5rem; padding-bottom: 0.5rem; }
    .chev { width: 1.8rem; }
  }
</style>
