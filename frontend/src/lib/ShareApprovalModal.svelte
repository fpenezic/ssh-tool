<script lang="ts">
  import { onMount } from "svelte";
  import { StrayClick } from "./strayClick";
  // A browser guest is waiting to join a shared session. Every connection gets
  // its own join code; the host allows only when the guest reads out the code
  // shown here, so a second holder of the link (a different code) is denied.
  // Deny is the default focus - joining a terminal (especially a control share)
  // is not something to wave through.
  interface Props {
    remoteIp: string;
    joinCode: string; // this connection's words
    level: string; // "read" | "control"
    queueLength: number;
    onRespond: (decision: "allow" | "deny") => void | Promise<void>;
  }
  let { remoteIp, joinCode, level, queueLength, onRespond }: Props = $props();

  // Only a click meant for this guest lets them in: the one before may just
  // have been answered by a double-click.
  const clicks = new StrayClick();
  onMount(() => clicks.watch());

  const isControl = $derived(level === "control");

  let denyBtn = $state<HTMLButtonElement>();
  $effect(() => {
    denyBtn?.focus();
  });
</script>

<div class="overlay" role="presentation">
  <div class="modal" role="dialog" aria-modal="true" aria-label="Guest join request">
    <h2>Someone wants to join your session</h2>

    <div class="row">
      <span class="label">From</span>
      <span class="ip">{remoteIp}</span>
    </div>

    <div class="row">
      <span class="label">Access</span>
      <span class="level" class:control={isControl}>
        {isControl ? "Full control - they can type in your terminals" : "Read-only"}
      </span>
    </div>

    <div class="fp-block">
      <div class="fp-title">Join code for this request:</div>
      <div class="fp-words">{joinCode}</div>
      <div class="fp-hint">
        Ask your guest (phone / chat) to read out the code on their screen. Allow only if it is exactly this one - another code means someone else opened the link.
      </div>
    </div>

    {#if queueLength > 0}
      <div class="more">{queueLength} more request{queueLength === 1 ? "" : "s"} waiting.</div>
    {/if}

    <div class="actions">
      <button bind:this={denyBtn} class="deny" onclick={() => onRespond("deny")}>Deny</button>
      <button class="allow" class:danger={isControl} onclick={(e) => { if (clicks.meant(e)) void onRespond("allow"); }}>
        {isControl ? "Allow control" : "Allow"}
      </button>
    </div>
  </div>
</div>

<style>
  .overlay {
    position: fixed;
    inset: 0;
    background: rgba(0, 0, 0, 0.55);
    display: flex;
    align-items: center;
    justify-content: center;
    z-index: 340;
  }
  .modal {
    background: var(--base, #1e1e2e);
    color: var(--text, #cdd6f4);
    border: 1px solid var(--surface1, #45475a);
    border-radius: var(--r-lg);
    padding: 1.3rem 1.5rem;
    width: min(30rem, 92vw);
    box-shadow: 0 12px 40px rgba(0, 0, 0, 0.5);
  }
  h2 {
    margin: 0 0 0.9rem;
    font-size: var(--fs-lg);
  }
  .row {
    display: flex;
    gap: 0.6rem;
    align-items: baseline;
    margin-bottom: 0.5rem;
  }
  .label {
    width: 4rem;
    color: var(--subtext0, #a6adc8);
    font-size: var(--fs-sm);
  }
  .ip {
    font-family: monospace;
  }
  .level {
    color: var(--subtext1, #bac2de);
  }
  .level.control {
    color: var(--red, #f38ba8);
    font-weight: 600;
  }
  .fp-block {
    margin: 0.9rem 0;
    padding: 0.8rem;
    background: var(--mantle, #181825);
    border-radius: var(--r-md);
    border: 1px solid var(--surface0, #313244);
  }
  .fp-title {
    font-size: var(--fs-sm);
    color: var(--subtext0, #a6adc8);
    margin-bottom: 0.4rem;
  }
  .fp-words {
    font-family: monospace;
    font-size: var(--fs-xl);
    font-weight: 700;
    color: var(--blue, #89b4fa);
    letter-spacing: 0.02em;
  }
  .fp-hint {
    margin-top: 0.5rem;
    font-size: var(--fs-sm);
    color: var(--overlay1, #7f849c);
  }
  .more {
    font-size: var(--fs-sm);
    color: var(--subtext0, #a6adc8);
    margin-bottom: 0.6rem;
  }
  .actions {
    display: flex;
    justify-content: flex-end;
    gap: 0.6rem;
    margin-top: 0.6rem;
  }
  button {
    padding: 0.45rem 1.1rem;
    border-radius: var(--r-md);
    border: 1px solid var(--surface1, #45475a);
    background: var(--surface0, #313244);
    color: var(--text, #cdd6f4);
    cursor: pointer;
    font-size: var(--fs-md);
  }
  button.deny {
    border-color: var(--overlay0, #6c7086);
  }
  button.allow {
    background: var(--blue, #89b4fa);
    color: var(--base, #1e1e2e);
    border-color: var(--blue, #89b4fa);
    font-weight: 600;
  }
  button.allow.danger {
    background: var(--red, #f38ba8);
    border-color: var(--red, #f38ba8);
  }
</style>
