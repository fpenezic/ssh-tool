<script lang="ts">
  // 5-segment strength bar + label + optional feedback list. Reactive
  // to the bound `password` prop so callers just pass the current
  // input value.

  import { estimateStrength } from "./passwordStrength";

  interface Props {
    password: string;
    showFeedback?: boolean;
  }
  let { password, showFeedback = true }: Props = $props();

  const result = $derived(estimateStrength(password));
  // The other tips open on a click (a tooltip is no use by keyboard or
  // touch); only then the meter grows.
  let allTips = $state(false);

  const COLORS = ["var(--red)", "var(--peach)", "var(--yellow)", "var(--green)", "var(--sapphire)"];
</script>

<div class="meter" class:empty={!password}>
  <div class="bar">
    {#each [0, 1, 2, 3, 4] as i (i)}
      <span
        class="seg"
        style:background={i <= result.score && password ? COLORS[result.score] : "var(--surface0)"}
      ></span>
    {/each}
  </div>
  <div class="row">
    <span class="label" style:color={password ? COLORS[result.score] : "var(--overlay0)"}>
      {result.label}
    </span>
    {#if password}
      <span class="entropy">~{Math.round(result.entropy)} bits</span>
    {/if}
  </div>
  {#if showFeedback}
    <!-- One line, always reserved: a list that grew while typing pushed the
         buttons below it away from the cursor. The other tips open on a
         click of "+N more". -->
    {@const tips = password ? result.feedback : []}
    {#if allTips && tips.length > 1}
      <ul class="all">
        {#each tips as f (f)}<li>{f}</li>{/each}
      </ul>
      <button type="button" class="more" onclick={() => (allTips = false)}>fewer tips</button>
    {:else}
      <div class="feedback">
        {#if tips.length > 0}<span class="tip">{tips[0]}</span>{#if tips.length > 1}<button type="button" class="more" aria-expanded="false" onclick={() => (allTips = true)}>+{tips.length - 1} more</button>{/if}{/if}
      </div>
    {/if}
  {/if}
</div>

<style>
  .meter {
    display: flex;
    flex-direction: column;
    gap: 0.25rem;
    font-size: var(--fs-sm);
    margin-top: 0.3rem;
  }
  .bar { display: flex; gap: 2px; height: 4px; }
  .seg {
    flex: 1;
    border-radius: var(--r-sm);
    transition: background 0.2s ease;
  }
  .row {
    display: flex;
    justify-content: space-between;
    align-items: baseline;
    color: var(--subtext0);
  }
  .label { font-weight: 600; font-size: var(--fs-sm); }
  .entropy { color: var(--overlay0); font-size: var(--fs-xs); }
  .feedback {
    margin: 0;
    color: var(--overlay1);
    font-size: var(--fs-xs);
    line-height: 1.4;
    min-height: 1.4em;
    display: flex; gap: 0.4em; align-items: baseline;
  }
  /* The tip shortens, the button always stays visible. */
  .tip { flex: 1 1 auto; min-width: 0; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
  .feedback .more { flex: 0 0 auto; white-space: nowrap; }
  .more { background: none; border: 0; padding: 0; font: inherit; color: var(--sapphire-text); cursor: pointer; text-decoration: underline; align-self: flex-start; }
  .all { margin: 0; padding-left: 1rem; color: var(--overlay1); font-size: var(--fs-xs); line-height: 1.4; }
</style>
