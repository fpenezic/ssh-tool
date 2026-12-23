<script lang="ts">
  // Badge on a connection row with persistent sessions: how many, and folds
  // their rows away / back on click.
  import { treeSessions } from "./treeSessions.svelte";
  import { collapsedSessions } from "./treeState.svelte";
  import { IconTerminal } from "./iconMap";

  let { connId }: { connId: string } = $props();
  const n = $derived(treeSessions.of(connId).length);
  const folded = $derived(collapsedSessions.isExpanded(connId));
</script>

{#if n > 0}
  <button
    class="ts-toggle"
    class:folded
    title={folded ? `Show ${n} session${n === 1 ? "" : "s"}` : `Hide session${n === 1 ? "" : "s"}`}
    onclick={(e) => { e.stopPropagation(); collapsedSessions.toggle(connId); }}
    ondblclick={(e) => e.stopPropagation()}
    onmousedown={(e) => e.stopPropagation()}
    onkeydown={(e) => { if (e.key === "Enter" || e.key === " ") e.stopPropagation(); }}
  ><IconTerminal size={10} />{n}</button>
{/if}

<style>
  .ts-toggle {
    flex-shrink: 0; display: inline-flex; align-items: center; gap: 0.15rem;
    font: inherit; font-size: var(--fs-xs); line-height: 1;
    margin-right: 0.25rem; padding: 0.1rem 0.3rem; border: 0; border-radius: var(--r-md);
    color: var(--tint-text, var(--blue-text)); background: color-mix(in srgb, var(--blue) 14%, transparent);
    cursor: pointer;
  }
  .ts-toggle.folded { background: transparent; color: var(--overlay1); }
  .ts-toggle:hover { color: var(--tint-text, var(--blue-text)); background: color-mix(in srgb, var(--blue) 24%, transparent); }
</style>
