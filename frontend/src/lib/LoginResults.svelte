<script lang="ts">
  // What "Check all logins" found, a line for each connection.
  import type { LoginResult } from "./credentialLogins";
  import { connectionCheck } from "./connectionCheck.svelte";
  import { view } from "./stores.svelte";
  import { IconAlertTriangle, IconCheck, IconX } from "./iconMap";

  // onLeave runs before the tree is shown, for a dialog that is in the way.
  let { results, onLeave }: { results: LoginResult[]; onLeave?: () => void } = $props();
  function show(id: string) {
    onLeave?.();
    void view.reveal("connection", id);
  }
</script>

<ul>
  {#each results as r (r.id)}
    <li>
      <span class="mark {r.tone}" aria-hidden="true">{#if r.tone === "ok"}<IconCheck size={13} />{:else if r.tone === "warn"}<IconAlertTriangle size={13} />{:else}<IconX size={13} />{/if}</span>
      <button type="button" class="link" title="Check it again, step by step" onclick={() => void connectionCheck.open(r.id)}>{r.name}</button>
      <span class="muted">{r.text}{#if r.why}<br />{r.why}{/if}</span>
      <button type="button" class="link show" onclick={() => show(r.id)}>Show in tree</button>
    </li>
  {/each}
</ul>

<style>
  .muted { color: var(--overlay0); font-size: var(--fs-xs); }
  .link { background: none; border: 0; padding: 0; color: var(--text); font: inherit; font-size: var(--fs-sm); font-weight: 600; cursor: pointer; }
  .link:hover { text-decoration: underline; }
  ul { list-style: none; margin: 0.4rem 0; padding: 0; display: flex; flex-direction: column; gap: 0.25rem; }
  .show { margin-left: auto; font-weight: 400; font-size: var(--fs-xs); color: var(--subtext0); white-space: nowrap; }
  li { display: flex; gap: 0.5rem; align-items: baseline; font-size: var(--fs-sm); }
  .mark { width: 1rem; display: inline-flex; justify-content: center; align-self: center; }
  .ok { color: var(--green-text, var(--green)); }
  .warn { color: var(--yellow-text); }
  .err { color: var(--red-text); }
</style>
