<script lang="ts">
  // What "Check all logins" found, a line for each connection.
  import { onDestroy } from "svelte";
  import type { LoginResult } from "./credentialLogins";
  import { connectionCheck } from "./connectionCheck.svelte";
  import { view } from "./stores.svelte";
  import { api } from "./api";
  import { toast } from "./toast.svelte.ts";
  import { errMsg } from "./connectErrors";
  import { IconAlertTriangle, IconCheck, IconX } from "./iconMap";

  // recheck runs the check again for these; without it new host keys are only named.
  // onLeave runs before the tree is shown, for a dialog that is in the way.
  let { results, running = false, recheck, onLeave }: { results: LoginResult[]; running?: boolean; recheck?: (ids: string[]) => void; onLeave?: () => void } = $props();
  // Behind a new bastion every server stops at the same key.
  const keys = $derived([...new Map(results.flatMap((r) => (r.newKey ? [[r.newKey.id, r.newKey] as const] : []))).values()]);
  let trusting = $state(false);
  let gone = false;
  onDestroy(() => { gone = true; });
  async function trustAll() {
    const ids = results.filter((r) => r.newKey).map((r) => r.id);
    trusting = true;
    try { await api.hostKeysTrust(keys.map((k) => k.id)); }
    catch (e) { toast.err(errMsg(e), 8000); }
    finally { trusting = false; }
    if (!gone) recheck?.(ids);
  }
  function show(id: string) {
    onLeave?.();
    void view.reveal("connection", id);
  }
</script>

{#if keys.length && recheck && !running}
  <div class="keys">
    <p>{keys.length === 1 ? "One host key is" : `${keys.length} host keys are`} new here. Compare {keys.length === 1 ? "it" : "them"} with what the administrator gave you, if you can.</p>
    <table>
      <tbody>
        {#each keys as k (k.id)}<tr><td>{k.hostname}{k.port === 22 ? "" : `:${k.port}`}</td><td class="muted">{k.key_type}</td><td class="fp">{k.fingerprint}</td></tr>{/each}
      </tbody>
    </table>
    <button type="button" class="trust" disabled={trusting} onclick={trustAll}>Trust &amp; remember {keys.length === 1 ? "it" : `all ${keys.length}`}, then sign in there</button>
  </div>
{/if}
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
  .keys { border: 1px solid var(--surface1); border-radius: var(--r-md); padding: 0.5rem 0.7rem; margin: 0.4rem 0; font-size: var(--fs-sm); }
  .keys p { margin: 0 0 0.4rem; }
  .keys table { border-collapse: collapse; display: block; max-height: 14rem; overflow: auto; }
  .keys td { padding: 0.1rem 0.8rem 0.1rem 0; white-space: nowrap; }
  .fp { font-family: ui-monospace, monospace; font-size: var(--fs-xs); user-select: text; }
  .trust {
    margin-top: 0.5rem; background: var(--primary); color: var(--on-accent); border: 0; border-radius: var(--r-sm);
    padding: 0.3rem 0.8rem; font: inherit; font-size: var(--fs-sm); font-weight: 600; cursor: pointer;
  }
  .trust:hover:not(:disabled) { background: var(--primary-hover); }
  .trust:disabled { opacity: 0.5; cursor: default; }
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
