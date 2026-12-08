<script lang="ts">
  // Inherit | On | Off as one segmented control.
  import { triOptions, triInheritedHint } from "./triState";

  let { value = $bindable(), label, inherited, from, title = "", note = "" }:
    { value: string; label: string; inherited: boolean; from?: string; title?: string; note?: string } = $props();

  function onKey(e: KeyboardEvent) {
    const step = e.key === "ArrowRight" || e.key === "ArrowDown" ? 1 : e.key === "ArrowLeft" || e.key === "ArrowUp" ? -1 : 0;
    if (!step) return;
    e.preventDefault();
    const i = triOptions.findIndex((o) => o.value === value);
    const next = (i + step + triOptions.length) % triOptions.length;
    value = triOptions[next].value;
    const group = (e.currentTarget as HTMLElement).parentElement;
    (group?.children[next] as HTMLElement | undefined)?.focus();
  }
</script>

<div class="tri" {title}>
  <span class="tri-label">{label}</span>
  <div class="tri-line">
    <div class="seg" role="radiogroup" aria-label={label}>
      {#each triOptions as o (o.value)}
        <button type="button" role="radio" aria-checked={value === o.value} class:active={value === o.value}
          tabindex={value === o.value ? 0 : -1} onclick={() => (value = o.value)} onkeydown={onKey}>{o.label}</button>
      {/each}
    </div>
    {#if value === ""}<span class="hint">{triInheritedHint(inherited, from)}</span>{/if}
  </div>
  {#if note}<span class="hint">{note}</span>{/if}
</div>

<style>
  .tri { display: flex; flex-direction: column; gap: 0.25rem; min-width: 0; font-size: var(--fs-sm); color: var(--subtext0); }
  .tri-line { display: flex; align-items: center; flex-wrap: wrap; gap: 0.5rem; }
  .seg { display: inline-flex; border: 1px solid var(--surface0); border-radius: var(--r-sm); overflow: hidden; }
  button {
    background: var(--mantle); color: var(--subtext0); border: 0;
    padding: 0.35rem 0.75rem; font: inherit; cursor: pointer;
  }
  button + button { border-left: 1px solid var(--surface0); }
  button:hover { background: var(--surface0); }
  button.active { background: var(--surface1); color: var(--text); font-weight: 600; }
  button:focus-visible { outline: 1px solid var(--blue); outline-offset: -1px; }
  .hint { font-size: var(--fs-xs); color: var(--overlay1, var(--subtext0)); line-height: 1.3; }
</style>
