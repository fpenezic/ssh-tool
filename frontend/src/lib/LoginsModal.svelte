<script lang="ts">
  // Check all logins of a folder or selection: signs in on each with what is
  // saved, one after another, without opening a shell.
  import { onMount } from "svelte";
  import { api } from "./api";
  import { askOpen, openTarget } from "./askOpen";
  import { checkLogin, type LoginResult } from "./credentialLogins";
  import { fleet, fleetHostName, type FleetOpen } from "./fleetStore.svelte";
  import FleetShell from "./FleetShell.svelte";
  import { tree } from "./stores.svelte";
  import { openTogether } from "./openTogether";
  import LoginResults from "./LoginResults.svelte";

  let { scope }: { scope: FleetOpen } = $props();

  // One that is switched off is not signed in to, as in the check of a credential.
  const ids = $derived(scope.ids.filter((id) => {
    if (!id.startsWith("dyn:")) return !tree.isConnectionDisabled(id);
    const t = openTarget(id);
    return !t?.folderId || !tree.isDynamicEntryDisabled(t.folderId, id.slice(4));
  }));
  let results = $state<LoginResult[]>([]);
  let running = $state(false);
  let stopped = false;
  let run = ""; // the check under way, for its cancel

  async function check() {
    if (running) return;
    running = true;
    stopped = false;
    try {
      if (!(await askOpen(ids))) return;
      results = [];
      // One answer about a VPN counts for all of them.
      await openTogether([...ids], async () => {
        for (const id of ids) {
          if (stopped) break;
          run = crypto.randomUUID();
          const r = await checkLogin({ id, name: fleetHostName(id) }, run);
          if (stopped) break;
          results = [...results, r];
        }
      });
    } finally {
      running = false;
    }
  }
  function stop() {
    stopped = true;
    if (running && run) void api.connectionCheckCancel(run);
  }
  onMount(() => { void check(); return stop; });

  const bad = $derived(results.filter((r) => r.tone === "err").length);
  const open = $derived(results.filter((r) => r.tone === "warn").length);
  const said = $derived(running ? `Checking ${Math.min(results.length + 1, ids.length)} of ${ids.length}...`
    : !results.length ? "" : [`${results.length - bad - open} of ${results.length} sign in`, bad ? `${bad} do${bad === 1 ? "es" : ""} not` : "", open ? `${open} would ask you for something` : "",
      results.length < ids.length ? `stopped before the other ${ids.length - results.length}` : ""].filter(Boolean).join(", ") + ".");
</script>

<FleetShell
  title="Check all logins"
  sub={`${scope.label} · ${ids.length} host${ids.length === 1 ? "" : "s"} · signs in with what is saved, opens no shell`}
  onClose={() => fleet.close()}
>
  {#if said}<p class="fdim" role="status">{said}</p>{/if}
  <LoginResults {results} onLeave={() => fleet.close()} />

  {#snippet footer()}
    <button class="fbtn" onclick={() => fleet.close()}>Close</button>
    {#if running}
      <button class="fbtn" onclick={stop}>Stop</button>
    {:else}
      <button class="fbtn primary" onclick={check}>{results.length ? "Check again" : "Check"}</button>
    {/if}
  {/snippet}
</FleetShell>
