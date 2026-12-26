<script lang="ts">
  // Over a local shell that cannot use the connections of the tree by name yet:
  // stays until it is closed, since it is needed once a command has failed.
  import { api } from "./api";
  import { shellOffers, shellSshSetting } from "./shellReach.svelte";
  import { reopenLocalShell } from "./sessionSpec";
  import { paneTabs, sessions, view } from "./stores.svelte";
  import { toast } from "./toast.svelte.ts";
  import { errMsg } from "./connectErrors";
  import { IconX } from "./iconMap";

  let { sessionId }: { sessionId: string } = $props();

  async function openNew() {
    const s = sessions.tabs.find((t) => t.sessionId === sessionId);
    if (!s) return;
    try {
      const r = await reopenLocalShell(s);
      paneTabs.addTab(r.sessionId, r.name); // this one still cannot, and goes on saying so
    } catch (e) {
      toast.err(`Failed to open local shell: ${errMsg(e)}`);
    }
  }
  function close() {
    delete shellOffers[sessionId];
    // Seen, and not wanted: later shells do not say it again.
    if (!shellSshSetting.on) void api.settingsSet("shell_ssh_offered", "99").catch(() => {});
  }
</script>

<div class="offer" role="note">
  {#if shellSshSetting.on}
    <span>Shells opened from now on can use your connections by name, this one cannot.</span>
    <button type="button" onclick={openNew}>Open a new shell</button>
  {:else}
    <span><code>ssh</code>, <code>scp</code> and <code>git</code> do not know your connections here. They can, by name.</span>
    <button type="button" onclick={() => view.setTabSettingsSection("shells")}>Set it up</button>
  {/if}
  <button type="button" class="x" aria-label="Close" title="Close, and do not say it again" onclick={close}><IconX size={12} /></button>
</div>

<style>
  .offer {
    display: flex; align-items: center; gap: 0.6rem; padding: 0.2rem 0.6rem;
    background: var(--mantle); border-bottom: 1px solid var(--surface0);
    color: var(--subtext0); font-size: var(--fs-xs);
  }
  .offer span { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  button {
    background: var(--surface0); color: var(--text); border: 0; border-radius: var(--r-sm);
    padding: 0.15rem 0.5rem; font: inherit; cursor: pointer; white-space: nowrap;
  }
  button:hover { background: var(--surface1); }
  .x { margin-left: auto; background: none; display: inline-flex; padding: 0.15rem; color: var(--subtext0); }
</style>
