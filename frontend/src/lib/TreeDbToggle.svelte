<script lang="ts">
  // Badge on a connection row that has database or Kafka rows under it: how
  // many, and a click folds them away / back. The same as TreeBookmarkToggle.
  import { onMount } from "svelte";
  import { dbTreeRows, kafkaTreeRow } from "./dbState.svelte";
  import { tree } from "./stores.svelte";
  import { collapsedDbs } from "./treeState.svelte";
  import { IconDb, IconKafka } from "./iconMap";

  let { connId }: { connId: string } = $props();
  onMount(() => void collapsedDbs.load());
  const dbs = $derived(dbTreeRows(tree.connectionById(connId)).length);
  const kafka = $derived(!!kafkaTreeRow(tree.connectionById(connId)));
  const n = $derived(dbs + (kafka ? 1 : 0));
  const what = $derived([dbs ? `${dbs} database${dbs === 1 ? "" : "s"}` : "", kafka ? "Kafka" : ""].filter(Boolean).join(" and "));
  const folded = $derived(collapsedDbs.isExpanded(connId));
</script>

{#if n > 0}
  <button
    class="db-toggle"
    class:folded
    title={folded ? `Show ${what}` : `Fold away ${what}`}
    onclick={(e) => { e.stopPropagation(); collapsedDbs.toggle(connId); }}
    ondblclick={(e) => e.stopPropagation()}
    onkeydown={(e) => { if (e.key === "Enter" || e.key === " ") e.stopPropagation(); /* the button's, not the row's */ }}
    onmousedown={(e) => e.stopPropagation()}
  >{#if dbs}<IconDb size={10} />{:else}<IconKafka size={10} />{/if}{n}</button>
{/if}

<style>
  .db-toggle {
    flex-shrink: 0; display: inline-flex; align-items: center; gap: 0.15rem;
    font: inherit; font-size: var(--fs-xs); line-height: 1;
    margin-right: 0.25rem; padding: 0.1rem 0.3rem; border: 0; border-radius: var(--r-md);
    color: var(--tint-text, var(--teal-text)); background: color-mix(in srgb, var(--teal) 14%, transparent);
    cursor: pointer;
  }
  .db-toggle.folded { background: transparent; color: var(--overlay1); }
  .db-toggle:hover { color: var(--tint-text, var(--teal-text)); background: color-mix(in srgb, var(--teal) 24%, transparent); }
</style>
