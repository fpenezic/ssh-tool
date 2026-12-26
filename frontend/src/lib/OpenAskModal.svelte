<script lang="ts">
  // A yes or no before something opens: a VPN set to ask, a connection that
  // asks before the local shell goes to it. From the backend, at any moment.
  import { claimKeyboard } from "./paneFocus";

  let { title, text, note = "", okLabel, noLabel = "Not now", unasked = false, onRespond }:
    { title: string; text: string; note?: string; okLabel: string; noLabel?: string; unasked?: boolean; onRespond: (answers: string[] | null) => void } = $props();

  $effect(() => claimKeyboard());

  // It can come up while someone is typing: keys and clicks meant for what was
  // there before do not answer it.
  const since = Date.now();
  const meant = () => Date.now() - since > 600;
  const yes = () => { if (meant()) onRespond(["yes"]); };
  const no = () => { if (meant()) onRespond(null); };
  function onKey(e: KeyboardEvent) {
    if (e.repeat && e.key !== "Tab") return; // held down since before
    if (e.key === "Tab") { // stays between the two buttons
      e.preventDefault();
      const [first, last] = box ? [...box.querySelectorAll("button")] : [];
      const at = document.activeElement;
      (at === first || (at !== last && e.shiftKey) ? last : first)?.focus();
      return;
    }
    if (e.key === "Escape") { e.preventDefault(); no(); }
    // Asked by nobody here: Enter is most likely for the terminal.
    else if (e.key === "Enter" && !unasked && e.target === box) { e.preventDefault(); yes(); }
  }
  let box: HTMLDivElement | undefined = $state();
  $effect(() => {
    const was = document.activeElement as HTMLElement | null;
    box?.focus();
    return () => { if (was?.isConnected) was.focus(); };
  });
</script>

<div class="overlay" role="dialog" aria-modal="true" aria-label={title} tabindex="-1" bind:this={box} onkeydown={onKey}>
  <div class="modal">
    <h1>{title}</h1>
    <p>{text}</p>
    {#if note}<p class="dim">{note}</p>{/if}
    <div class="row">
      <button type="button" onclick={no}>{noLabel}</button>
      <button type="button" class="primary" onclick={yes}>{okLabel}</button>
    </div>
  </div>
</div>

<style>
  .overlay {
    position: fixed; inset: 0; background: rgba(0,0,0,0.6);
    display: flex; align-items: center; justify-content: center;
    /* As AuthPromptModal: raised in the middle of a connect. */
    z-index: 9550; outline: none;
  }
  .modal {
    background: var(--base); color: var(--text);
    border: 1px solid var(--surface0); border-radius: var(--r-md);
    width: min(420px, 92vw); padding: 1.25rem; box-shadow: 0 10px 40px rgba(0,0,0,0.6);
  }
  h1 { margin: 0; font-size: var(--fs-md); font-weight: 600; }
  p { margin: 0.6rem 0; font-size: var(--fs-sm); line-height: 1.5; }
  .dim { color: var(--subtext0); }
  .row { display: flex; justify-content: flex-end; gap: 0.5rem; margin-top: 1rem; }
  button {
    background: var(--surface0); color: var(--text); border: 1px solid var(--surface1);
    border-radius: var(--r-md); font: inherit; font-size: var(--fs-sm); padding: 0.35rem 0.9rem; cursor: pointer;
  }
  button.primary { background: var(--blue); color: var(--base); border-color: var(--blue); }
</style>
