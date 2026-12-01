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
         buttons below it away from the cursor. The other tips are in the
         tooltip. -->
    {@const tips = password ? result.feedback : []}
    <div class="feedback" title={tips.join("\n")}>
      {#if tips.length > 0}{tips[0]}{#if tips.length > 1}<span class="more"> (+{tips.length - 1} more)</span>{/if}{/if}
    </div>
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
    white-space: nowrap; overflow: hidden; text-overflow: ellipsis;
  }
  .more { color: var(--overlay0); }
</style>
