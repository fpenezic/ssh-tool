<script lang="ts">
  import { promptModal } from "./promptModal.svelte.ts";
  import { clickOutside } from "./clickOutside";
  import FolderTreePicker from "./FolderTreePicker.svelte";

  let inputValue = $state("");
  let inputEl = $state<HTMLInputElement | null>(null);

  $effect(() => {
    if (promptModal.pending) {
      inputValue = promptModal.pending.defaultValue;
      // focus after the DOM updates
      setTimeout(() => inputEl?.focus(), 0);
    }
  });

  function onConfirm() { promptModal.confirm(inputValue); }
  function onCancel()  { promptModal.cancel(); }

  function onKey(e: KeyboardEvent) {
    if (e.key === "Enter")  { e.preventDefault(); onConfirm(); }
    if (e.key === "Escape") { e.preventDefault(); onCancel(); }
  }
</script>

{#if promptModal.pending}
<!-- svelte-ignore a11y_no_static_element_interactions -->
<div class="overlay" onkeydown={onKey} role="dialog" aria-modal="true" tabindex="-1">
  <!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
  <div class="modal" role="document" use:clickOutside={{ onOutside: onCancel }} onkeydown={(e) => e.stopPropagation()}>
    <p class="msg">{promptModal.pending.message}</p>
    <input
      bind:this={inputEl}
      bind:value={inputValue}
      class="inp"
      type={promptModal.pending.password ? "password" : "text"}
      autocomplete={promptModal.pending.password ? "current-password" : "off"}
      onkeydown={onKey}
      spellcheck="false"
    />
    {#if promptModal.pending.folder}
      {@const f = promptModal.pending.folder}
      <div class="where">
        <span class="msg">Where</span>
        {#if f.near}
          <!-- The selected folder is only a guess: the other likely place is one click away. -->
          <div class="places" role="group" aria-label="Where">
            <button type="button" aria-pressed={f.value === ""} class:on={f.value === ""} onclick={() => (f.value = "")}>Top level</button>
            <button type="button" aria-pressed={f.value === f.near} class:on={f.value === f.near} onclick={() => (f.value = f.near)}>Inside {f.items.find((i) => i.value === f.near)?.path ?? "the selected folder"}</button>
          </div>
        {/if}
        <FolderTreePicker items={f.items} value={f.value} extra={{ value: "", path: "Top level" }} onChange={(v) => (f.value = v)} />
      </div>
    {/if}
    <div class="row">
      <button onclick={onCancel}>Cancel</button>
      <button class="primary" onclick={onConfirm}>OK</button>
    </div>
  </div>
</div>
{/if}

<style>
  .overlay {
    position: fixed; inset: 0;
    background: rgba(0,0,0,0.6);
    display: flex; align-items: center; justify-content: center;
    /* Above UpdateModal (z 9001) so prompts triggered from any
       9000-tier sheet still land in front. */
    z-index: 9500;
  }
  .modal {
    background: var(--base); color: var(--text);
    border: 1px solid var(--surface0); border-radius: var(--r-md);
    width: min(380px, 90vw);
    padding: 1.1rem 1.3rem;
    box-shadow: 0 10px 40px rgba(0,0,0,0.5);
    display: flex; flex-direction: column; gap: 0.7rem;
  }
  .msg { margin: 0; font-size: var(--fs-md); color: var(--subtext0); }
  .places { display: flex; gap: 0.4rem; flex-wrap: wrap; }
  .places button { border: 1px solid var(--surface1); }
  .places .on { border-color: var(--blue); background: color-mix(in oklab, var(--blue) 18%, transparent); }
  .where { display: flex; flex-direction: column; gap: 0.3rem; }
  .inp {
    width: 100%; box-sizing: border-box;
    background: var(--mantle); color: var(--text);
    border: 1px solid var(--surface1); border-radius: var(--r-sm);
    padding: 0.4rem 0.6rem; font: inherit; font-size: var(--fs-md);
    outline: none;
  }
  .inp:focus { border-color: var(--blue); }
  .row { display: flex; justify-content: flex-end; gap: 0.5rem; }
  button {
    background: var(--surface0); color: var(--text); border: 0;
    padding: 0.35rem 0.8rem; border-radius: var(--r-sm);
    cursor: pointer; font: inherit;
  }
  button:hover { background: var(--surface1); }
  button.primary { background: var(--primary); color: var(--on-accent); font-weight: 600; }
  button.primary:hover { background: var(--sapphire); }
</style>
